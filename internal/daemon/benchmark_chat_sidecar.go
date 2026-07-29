package daemon

import (
	"context"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// benchmarkChatSidecarStartTimeout bounds the wait for a self-started chat host to serve. It is
// generous because the wait is real work, not slack: provisioning a GGUF that is not on disk yet
// plus loading several gigabytes of weights takes minutes on a cold host, and giving up early
// would reintroduce the exact failure this exists to fix.
const benchmarkChatSidecarStartTimeout = 10 * time.Minute

// benchmarkChatSidecarPollInterval is how often the health probe is retried while waiting.
const benchmarkChatSidecarPollInterval = 500 * time.Millisecond

// ensureBenchmarkChatSidecar guarantees the bundled chat host is serving before the benchmark
// builds its provider list, starting one if nothing is.
//
// THE DEFECT THIS CLOSES: local models moved behind a sidecar the DAEMON owns, and the benchmark
// runtime only ever probed for it. With the daemon stopped, the probe failed, the bundled provider
// was silently pruned, and `models exercise` could no longer measure a local model at all. The
// advice it logged, start the daemon, is the opposite of the documented practice: a daemon running
// during a benchmark adds host and writer contention that skews the measurement, so the operator
// was told to choose between measuring a local model and measuring it cleanly.
//
// It reuses the DAEMON'S OWN startup path rather than a simplified one. That is the point: the
// path resolves the effective model, provisions the GGUF, applies host-adaptive tuning, and hot
// restarts onto a preferred GPU backend when one is available. A benchmark that skipped any of
// that would run on a different backend, with different tuning, than production does, and report
// its latency as though it were the same thing.
//
// Returns a stop function that is always safe to call.
func ensureBenchmarkChatSidecar(ctx context.Context, cfg *core.Config) (stop func(), started bool) {
	noop := func() {}
	if cfg == nil {
		return noop, false
	}
	if _, enabled := llm.EffectiveChatHost(cfg); !enabled {
		return noop, false
	}
	// Something is already serving: a running daemon, or another instance's sidecar on the same
	// port. Adopt it rather than racing a second process onto the port.
	if bundledChatSidecarReachable(ctx) {
		return noop, false
	}

	sidecarCtx, cancel := context.WithCancel(ctx)
	d := &Daemon{cfg: cfg}
	d.startChatSidecar(sidecarCtx)

	if err := waitForChatSidecar(sidecarCtx, benchmarkChatSidecarStartTimeout); err != nil {
		cancel()
		d.wg.Wait()
		log.Warn().Err(err).
			Msg("benchmark: the bundled chat host did not come up; local models cannot be measured this run")
		return noop, false
	}

	return func() {
		cancel()
		d.wg.Wait()
	}, true
}

// waitForChatSidecar blocks until the chat host answers its health endpoint, ctx is cancelled, or
// the timeout elapses.
func waitForChatSidecar(ctx context.Context, timeout time.Duration) error {
	port := llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(benchmarkChatSidecarPollInterval)
	defer ticker.Stop()
	for {
		probeCtx, cancel := context.WithTimeout(ctx, benchmarkChatSidecarPollInterval)
		err := probeChatHealth(probeCtx, port)
		cancel()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("chat host did not serve on port %d within %s: %w", port, timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
