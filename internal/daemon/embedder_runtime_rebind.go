package daemon

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
)

// runtimeRebindPollInterval is how often the watcher samples the embedding
// client's runtime tier. Recall poisoning by floor-dim vectors is a slow-burn
// correctness defect, not a latency-critical one, so a coarse poll keeps the
// watcher cheap while still catching a degrade within seconds.
const runtimeRebindPollInterval = 10 * time.Second

// startEmbedderRuntimeRebindWatcher launches the runtime-health watcher that
// rebinds the shared embedding client to the healthy bundled sidecar when the
// configured provider silently degrades to the n-gram floor at runtime. It is a
// no-op when the bundled engine is selected (the engine already owns this client
// via the sidecar supervisor's OnHealthy/OnUnavailable, so there is no separate
// configured provider to degrade) — the watcher only guards a config-resolved
// provider that can rot underneath us while its process stays up. Runs under the
// daemon WaitGroup so shutdown reaps it.
func (d *Daemon) startEmbedderRuntimeRebindWatcher(ctx context.Context) {
	if llm.EffectiveEmbeddingEngine(d.cfg) == llm.EngineBundled {
		return
	}
	if d.embedClient == nil {
		return
	}
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.runEmbedderRuntimeRebindWatcher(ctx)
	}()
}

// runEmbedderRuntimeRebindWatcher polls the embedding client's runtime tier and,
// on a transition into the silent n-gram degrade, rebinds to the bundled sidecar
// exactly once — provided that sidecar is itself healthy and serves valid
// vectors. It debounces with a one-shot latch: after a rebind it waits for the
// tier to recover (RuntimeFallbackActive clears) before re-arming, so it never
// thrashes. When the sidecar is unhealthy it stays honest-degraded (no rebind,
// logged) rather than binding a broken endpoint. Blocks until ctx is cancelled.
func (d *Daemon) runEmbedderRuntimeRebindWatcher(ctx context.Context) {
	ticker := time.NewTicker(runtimeRebindPollInterval)
	defer ticker.Stop()

	// armed is the debounce latch: true while a fresh degrade is eligible to
	// trigger a rebind. It is consumed on a successful rebind and re-armed only
	// once the tier has recovered, so a single sustained degrade rebinds once.
	armed := true
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !d.embedClient.RuntimeFallbackActive() {
				armed = true // tier healthy (or recovered): re-arm for the next degrade
				continue
			}
			if !armed {
				continue // already rebound for this degrade episode; don't thrash
			}
			if d.rebindToBundledSidecar(ctx) {
				armed = false
			}
		}
	}
}

// rebindToBundledSidecar binds the shared embedding client to the bundled nomic
// sidecar after the SAME fail-closed validation the startup path uses, so a
// runtime rebind can never swap in a broken endpoint and poison the vector space.
// It returns true only when the rebind actually happened; an unhealthy or
// invalid sidecar returns false and leaves the client honestly degraded.
func (d *Daemon) rebindToBundledSidecar(ctx context.Context) bool {
	port := llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)
	if err := probeEmbedderHealth(ctx, port); err != nil {
		log.Warn().Int("port", port).Err(err).
			Msg("embedder degraded to n-gram floor at runtime, but the bundled sidecar is unhealthy; staying honest-degraded (no rebind)")
		return false
	}

	sidecarProvider := llm.SidecarProvider(port)
	validateCtx, cancel := context.WithTimeout(ctx, embedderSidecarValidateTimeout)
	err := llm.ValidateSidecarEmbeddings(validateCtx, llm.NewEmbeddingClient(sidecarProvider))
	cancel()
	if err != nil {
		log.Warn().Int("port", port).Err(err).
			Msg("embedder degraded to n-gram floor at runtime, but the bundled sidecar failed embedding validation; staying honest-degraded (no rebind)")
		return false
	}

	d.embedClient.BindProvider(sidecarProvider, llm.SidecarRuntimeToken(llm.BundledNomicGGUF))
	if d.appState != nil {
		d.appState.SetEmbeddingTier(llm.EmbeddingTier{
			Mode:     llm.EmbedModeProvider,
			Provider: sidecarProvider.Name,
			Model:    sidecarProvider.EmbeddingModel,
			URL:      sidecarProvider.URL,
			IsLocal:  true,
		})
	}
	log.Warn().Int("port", port).
		Msg("configured embedder degraded to the n-gram floor at runtime; rebound to the validated bundled sidecar to protect recall fidelity")
	return true
}
