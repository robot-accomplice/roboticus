package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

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
func ensureBenchmarkChatSidecar(ctx context.Context, cfg *core.Config) (stop func(), started bool, err error) {
	noop := func() {}
	if cfg == nil {
		return noop, false, nil
	}
	spec, enabled := llm.EffectiveChatHost(cfg)
	if !enabled {
		return noop, false, nil
	}
	// Something is already serving on the port: a running daemon, or another instance. Adopt it
	// rather than racing a second process onto one port, but ONLY once it is confirmed to be
	// serving the model this run is about to attribute its results to.
	//
	// THE DEFECT THIS NARROWS, and it invalidated a real measurement. Adoption was
	// reachability-only, so exercising one model while a daemon served another produced rows
	// labelled with the requested model and answered by the resident one: a 1.5B run came back
	// with a 7B's latency profile and nobody could see why from the output. That is the worst
	// possible failure for a benchmark, because every number is plausible and every one is about
	// a different model than the label claims.
	//
	// This check closes it ONLY for the configured host: it compares the served file with
	// spec.File, not with the label being exercised, and it never runs for a local provider that
	// is not the bundled route (loyd's "local-chat" on :11436). On 2026-11-24 loyd rows labelled
	// k2-horizon-1b-q8 were answered by the configured gemma file and this check passed. The
	// per-label check is llm.VerifyLocalServedModels, which the exercise command runs before any
	// row is written, and modelsampler records the served file on every row.
	//
	// Refusing is the only honest option. The port is fixed by the provider config, so this run
	// cannot serve its own model elsewhere, and it must not silently measure the wrong one.
	if bundledChatSidecarReachable(ctx) {
		port := llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)
		served, ok := llm.ProbeBundledChatModel(ctx, llm.SidecarBaseURL(port), benchmarkChatSidecarProbeTimeout)
		want := llm.SafeArtifactBasename(spec.File)
		switch {
		case !ok:
			return noop, false, fmt.Errorf(
				"a process is serving the chat sidecar port %d but will not say which model it has loaded; "+
					"stop it (`roboticus daemon stop`) so this run can start a sidecar it can attribute", port)
		// llama-server reports the full --model path as the id when no --alias is set, so compare
		// basenames: the same pinned file under an absolute path is the same model.
		case !strings.EqualFold(llm.SafeArtifactBasename(strings.TrimSpace(served)), want):
			return noop, false, fmt.Errorf(
				"the chat sidecar on port %d is serving %q, but this run is measuring %q; every row would be "+
					"labelled with the model you asked for and answered by the one already loaded. "+
					"Stop the daemon (`roboticus daemon stop`) or repin the host to the model you want to measure",
				port, served, want)
		}
		return noop, false, nil
	}

	sidecarCtx, cancel := context.WithCancel(ctx)
	d := &Daemon{cfg: cfg}
	d.startChatSidecar(sidecarCtx)

	if werr := waitForChatSidecar(sidecarCtx, benchmarkChatSidecarStartTimeout); werr != nil {
		cancel()
		d.wg.Wait()
		return noop, false, fmt.Errorf("the bundled chat host did not come up, so %q cannot be measured: %w",
			llm.SafeArtifactBasename(spec.File), werr)
	}

	return func() {
		cancel()
		d.wg.Wait()
	}, true, nil
}

// benchmarkChatSidecarProbeTimeout bounds the served-model probe. It is short: the endpoint is a
// loopback metadata read on a process already answering its health check, so a slow answer means
// something is wrong rather than busy.
const benchmarkChatSidecarProbeTimeout = 5 * time.Second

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
