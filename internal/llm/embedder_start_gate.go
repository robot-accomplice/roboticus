package llm

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// sidecarStartWait bounds how long an Embed call waits for the bundled sidecar to
// bind. Observed bind lag on loyd is 6–13 s (2026-11-18); a first GGUF provision
// can take longer. On expiry the client serves the n-gram floor with a WRN rather
// than block a turn forever.
const sidecarStartWait = 60 * time.Second

// startGate is the "embedder is still starting" state of a bundled-mode client
// (KOP-404). Before the sidecar binds, the client has no provider; without the
// gate, every early Embed silently returned 128-dim n-gram vectors that can never
// match the 768-dim sidecar queries. The gate makes those callers wait for the
// bind, a definite start failure, or the start wait — whichever comes first.
type startGate struct {
	started   chan struct{}
	startOnce sync.Once
	startWait time.Duration
}

// providerHooks holds callbacks that run after the provider changes, so holders
// of cached vectors (tool descriptors) re-embed under the new provider.
type providerHooks struct {
	mu    sync.Mutex
	hooks []func()
	// last is the provider identity the hooks last ran for. A bind or rebind to the same
	// identity changes nothing that a hook caches, so the hooks do not run again (#40).
	last string
}

// NewStartingEmbeddingClient builds a client for the bundled engine before its
// sidecar has bound. Embed waits for BindProvider, Rebind, or MarkStartFailed.
func NewStartingEmbeddingClient() *EmbeddingClient {
	ec := NewEmbeddingClient(nil)
	ec.started = make(chan struct{})
	ec.startWait = sidecarStartWait
	return ec
}

// Starting reports whether the client still waits for its embedder to bind.
func (ec *EmbeddingClient) Starting() bool {
	if ec == nil || ec.started == nil {
		return false
	}
	select {
	case <-ec.started:
		return false
	default:
		return true
	}
}

// MarkStartFailed records that the embedder will not bind in this boot and
// releases every waiting Embed to the n-gram floor.
func (ec *EmbeddingClient) MarkStartFailed(reason string) {
	if !ec.Starting() {
		return
	}
	log.Warn().Str("reason", reason).Msg("bundled embedder failed to start; serving n-gram fallback")
	ec.openStartGate()
}

// OnProviderChange registers fn to run after each BindProvider or Rebind.
func (ec *EmbeddingClient) OnProviderChange(fn func()) {
	ec.changeHooks.mu.Lock()
	defer ec.changeHooks.mu.Unlock()
	ec.changeHooks.hooks = append(ec.changeHooks.hooks, fn)
}

func (ec *EmbeddingClient) openStartGate() {
	if ec.started == nil {
		return
	}
	ec.startOnce.Do(func() { close(ec.started) })
}

func (ec *EmbeddingClient) waitForStart(ctx context.Context) {
	if !ec.Starting() {
		return
	}
	timer := time.NewTimer(ec.startWait)
	defer timer.Stop()
	select {
	case <-ec.started:
	case <-ctx.Done():
	case <-timer.C:
		log.Warn().Dur("waited", ec.startWait).Msg("bundled embedder did not bind in time; serving n-gram fallback")
		ec.openStartGate()
	}
}

// providerChanged opens the start gate and runs the change hooks when the provider identity
// changed. Callers set the provider and its runtime version first, so a hook sees the complete
// new state. A rebind to the same identity runs no hook: each hook run re-embeds every tool
// descriptor, and a flapping sidecar rebinds to the same provider every few seconds (#40).
func (ec *EmbeddingClient) providerChanged() {
	ec.openStartGate()
	id := ec.providerIdentity()
	ec.changeHooks.mu.Lock()
	prev := ec.changeHooks.last
	if id == prev {
		ec.changeHooks.mu.Unlock()
		log.Debug().Str("provider", id).Msg("embedder rebound to the same provider; change hooks not run")
		return
	}
	ec.changeHooks.last = id
	hooks := slices.Clone(ec.changeHooks.hooks)
	ec.changeHooks.mu.Unlock()
	log.Info().Str("from", prev).Str("to", id).Int("hooks", len(hooks)).Msg("embedder provider changed; running change hooks")
	for _, fn := range hooks {
		fn()
	}
}

// providerIdentity names what a change hook depends on: the endpoint and the vector space
// (model, prefix scheme, runtime). Two binds with the same identity produce the same vectors.
func (ec *EmbeddingClient) providerIdentity() string {
	url := ""
	if p := ec.provider.Load(); p != nil {
		url = p.URL
	}
	return url + "|" + ec.CurrentEmbeddingVersion()
}
