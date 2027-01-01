// Code organization: part of package daemon, split by responsibility to honor the ~500-line cap.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/proc"
)

// embedderLeaseStartTimeout bounds how long a started sidecar may take to report healthy. A cold
// start loads a 274 MB GGUF.
const embedderLeaseStartTimeout = 60 * time.Second

// embedderLeasePollInterval is how often a starting sidecar is asked for /health.
const embedderLeasePollInterval = 500 * time.Millisecond

// EmbedderLease is a validated bundled embedder sidecar that a caller may use until Release.
type EmbedderLease struct {
	// Port is where the sidecar listens (ROBOTICUS_EMBEDDER_PORT, else the default sidecar port).
	Port int
	// Reused is true when the sidecar was already live (a running daemon's, or another caller's)
	// and this lease only borrows it.
	Reused bool
	stop   func()
}

// Release stops the sidecar if this lease started it. A borrowed sidecar keeps running.
func (l *EmbedderLease) Release() {
	if l != nil && l.stop != nil {
		l.stop()
		l.stop = nil
	}
}

// EnsureBundledEmbedder returns a validated bundled embedder: the live one if there is one, else one
// it starts.
//
//   - Live: a sidecar on the port that passes ValidateSidecarEmbeddings (768-dim, semantically
//     ordered vectors, so not a stray process or the n-gram floor) is borrowed as it is.
//   - Occupied but invalid: refused, loudly. The process is not ours, so it is never stopped.
//   - Free: the provisioned llama-server is started on the port with the daemon's own launch
//     arguments, environment and sandbox, then validated. If another starter wins the port first,
//     the winner is borrowed instead.
//
// It never downloads the model: a gate that provisions what it checks passes on a host that was not
// ready. Both local release gates use it, so with a daemon running they share its sidecar, and
// without one each starts and stops its own; before this, embedder-check needed a daemon's sidecar
// and embedder-soak refused to run beside one, so the local phase could not pass in either state.
func EnsureBundledEmbedder(ctx context.Context, cfg *core.Config) (*EmbedderLease, error) {
	port := llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)
	if lease, err := borrowLiveEmbedder(ctx, port); lease != nil || err != nil {
		return lease, err
	}

	binPath := llm.SidecarBinaryPath(cfg)
	if _, err := llm.EnsureSidecarBinaryExecutable(binPath); err != nil {
		return nil, fmt.Errorf("bundled embedder runtime (llama-server) is not provisioned at %s: %w", binPath, err)
	}
	ggufPath := llm.BundledGGUFPath(cfg, llm.BundledNomicGGUF)
	if _, err := os.Stat(ggufPath); err != nil {
		return nil, fmt.Errorf("bundled embedding model is not provisioned at %s: %w", ggufPath, err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	p, err := proc.Start(runCtx, proc.Options{
		Command:     binPath,
		Args:        llamaServerArgs(ggufPath, port, cfg.Memory.EmbedderExtraArgs...),
		Env:         sidecarLibraryEnv(binPath),
		StderrLimit: proc.DefaultStderrLimit,
		Sandbox:     cfg.SandboxApplier(),
	})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("start bundled embedder on port %d: %w", port, err)
	}
	stop := func() {
		cancel()
		<-p.Done()
	}

	if err := waitEmbedderHealthy(runCtx, p, port); err != nil {
		stop()
		// Lost a race for the port: someone else's sidecar came up there first. Borrow it.
		if lease, borrowErr := borrowLiveEmbedder(ctx, port); lease != nil {
			return lease, nil
		} else if borrowErr != nil {
			return nil, borrowErr
		}
		return nil, err
	}
	if err := validateEmbedderAt(runCtx, port); err != nil {
		stop()
		return nil, fmt.Errorf("bundled embedder started on port %d but failed embedding validation: %w", port, err)
	}
	return &EmbedderLease{Port: port, stop: stop}, nil
}

// borrowLiveEmbedder returns a lease on a valid sidecar already on port, an error when the port is
// occupied by something that is not one, or (nil, nil) when nothing listens there.
func borrowLiveEmbedder(ctx context.Context, port int) (*EmbedderLease, error) {
	if !portListening(port) {
		return nil, nil
	}
	if err := validateEmbedderAt(ctx, port); err != nil {
		return nil, fmt.Errorf("port %d is in use by a process that is not a valid bundled embedder (%v); it is not ours to stop. Free the port or set %s", port, err, llm.EnvEmbedderPort)
	}
	return &EmbedderLease{Port: port, Reused: true}, nil
}

func validateEmbedderAt(ctx context.Context, port int) error {
	vctx, cancel := context.WithTimeout(ctx, embedderSidecarValidateTimeout)
	defer cancel()
	return llm.ValidateSidecarEmbeddings(vctx, llm.NewEmbeddingClient(llm.SidecarProvider(port)))
}

func portListening(port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(llm.SidecarHost, strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// waitEmbedderHealthy polls /health until the sidecar answers, exits, or the start timeout passes.
// An exit or a timeout carries llama-server's own output, so a crash on load is diagnosable.
func waitEmbedderHealthy(ctx context.Context, p *proc.Process, port int) error {
	deadline := time.NewTimer(embedderLeaseStartTimeout)
	defer deadline.Stop()
	tick := time.NewTicker(embedderLeasePollInterval)
	defer tick.Stop()
	for {
		if probeEmbedderHealth(ctx, port) == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.Done():
			return fmt.Errorf("bundled embedder exited before it was healthy: %v; llama-server: %s", p.ExitErr(), p.Diagnostic())
		case <-deadline.C:
			return errors.New("bundled embedder was not healthy within " + embedderLeaseStartTimeout.String() + "; llama-server: " + p.Diagnostic())
		case <-tick.C:
		}
	}
}
