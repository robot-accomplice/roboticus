// Code organization: part of package daemon, split by responsibility (~500-line cap).
//
// THE BENCHMARK'S EMBEDDER HOST. The sibling of benchmark_chat_sidecar.go, for the other half of
// the stack a Roboticus instance runs: the bundled nomic embedder.

package daemon

import (
	"context"
	"fmt"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// benchmarkEmbedderStartTimeout bounds the wait for a self-started embedder. It is shorter than the
// chat host's ten minutes because the pinned nomic GGUF is ~260MB rather than several gigabytes.
const benchmarkEmbedderStartTimeout = 3 * time.Minute

// benchmarkEmbedderPollInterval is how often the health probe is retried while waiting.
const benchmarkEmbedderPollInterval = 500 * time.Millisecond

// benchmarkEmbedderValidateTimeout bounds the one-shot embedding validation.
const benchmarkEmbedderValidateTimeout = 30 * time.Second

// ensureBenchmarkEmbedderSidecar guarantees the bundled embedder is serving AND returning real
// nomic vectors before the runtime builds its embedding client.
//
// THE DEFECT THIS CLOSES: the benchmark EMBEDS ITS QUERIES ON THE N-GRAM FLOOR WHILE THE STORED
// CORPUS IS NOMIC, which pins every semantic score to exactly zero.
//
// The daemon binds the sidecar provider to its embedding client after a validated health check
// (Daemon.runEmbedderSidecar), and its hourly backfill sweep writes 768-dimension nomic vectors
// for the rows the benchmark creates. Measured on vince 2026-11-19: batches of 35, 26 and 14 rows
// at 14:10:55, 15:11:55 and 16:12:55, each tagged embedding_version
// nomic-embed-text-v1.5|nomic-task-v1|sidecar-gguf-f7af6f66802f. So the CORPUS is correct.
//
// The benchmark runtime did neither half. It did not start the sidecar, and
// benchmarkEmbeddingClient resolved only from cfg.Providers, which holds no entry for the bundled
// engine. With embedding_engine unset -- the default, and what both measurement hosts run -- the
// lookup fell through to NewEmbeddingClient(nil), the n-gram floor, which returns 128 dimensions.
// A live, healthy embedder on the port changed nothing, because nothing rebinds that client.
//
// The consequence is sharper than a degraded score. Retriever.rankAndRenderEpisodicIDs scores a
// 128-dimension query vector against a stored 768-dimension blob, and vecmath.CosineSimilarity
// returns a hard 0 on any length mismatch. The blend is
// score = (1-hybridWeight)*lexical + hybridWeight*0, so the semantic term contributes nothing and
// DILUTES the lexical term by its own weight. Memory retrieval in the benchmark has been running
// on FTS and recency alone.
//
// That is the worst shape a benchmark can fail in: the MEMORY_RECALL rows still answer, still
// score plausibly off the lexical path, and measure retrieval the product does not use.
//
// Failing the run is the only honest option, for the same reason the chat host fails it. A
// benchmark that cannot embed the way production embeds is measuring a different system, and the
// n-gram fallback is silent by design, so nothing downstream would report the substitution.
//
// Returns a stop function that is always safe to call.
func ensureBenchmarkEmbedderSidecar(ctx context.Context, cfg *core.Config) (stop func(), started bool, err error) {
	noop := func() {}
	// A configured provider embedder resolves through cfg.Providers and needs no sidecar.
	if llm.EffectiveEmbeddingEngine(cfg) != llm.EngineBundled {
		return noop, false, nil
	}
	port := llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)

	// A throwaway Daemon reuses the daemon's OWN startup path, exactly as the chat host does: it
	// provisions the pinned GGUF, applies the same llama-server arguments and signs the runtime.
	// A simplified path would embed on a differently tuned server than production uses. Its
	// embedding client is a real one rather than nil only so the supervisor's callbacks have
	// something to bind to; the benchmark builds its own client from the same provider.
	d := &Daemon{cfg: cfg, embedClient: llm.NewEmbeddingClient(nil)}

	if probeEmbedderHealth(ctx, port) == nil {
		// Something is already serving: a running daemon, or another instance. Adopt it rather
		// than race a second llama-server onto one port.
		return noop, false, validateBenchmarkEmbedder(ctx, port)
	}

	sidecarCtx, cancel := context.WithCancel(ctx)
	d.startEmbedderSidecar(sidecarCtx)
	if werr := waitForEmbedderSidecar(sidecarCtx, port, benchmarkEmbedderStartTimeout); werr != nil {
		cancel()
		d.wg.Wait()
		return noop, false, fmt.Errorf("the bundled embedder did not come up, so memory retrieval "+
			"would silently run on the n-gram floor: %w", werr)
	}
	if verr := validateBenchmarkEmbedder(ctx, port); verr != nil {
		cancel()
		d.wg.Wait()
		return noop, false, verr
	}
	return func() {
		cancel()
		d.wg.Wait()
	}, true, nil
}

// validateBenchmarkEmbedder proves the host on the port returns real nomic vectors.
//
// A health check only proves a process answers. The n-gram floor also answers, with 128 dimensions
// instead of 768, which is precisely the substitution this file exists to detect.
func validateBenchmarkEmbedder(ctx context.Context, port int) error {
	probeCtx, cancel := context.WithTimeout(ctx, benchmarkEmbedderValidateTimeout)
	defer cancel()
	if err := llm.ValidateSidecarEmbeddings(probeCtx, llm.NewEmbeddingClient(llm.SidecarProvider(port))); err != nil {
		return fmt.Errorf("the embedder on port %d answers but does not return valid nomic vectors, "+
			"so every memory row would measure the n-gram fallback rather than the product: %w", port, err)
	}
	return nil
}

// waitForEmbedderSidecar polls the health endpoint until the host serves or the deadline passes.
func waitForEmbedderSidecar(ctx context.Context, port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(benchmarkEmbedderPollInterval)
	defer ticker.Stop()
	for {
		err := probeEmbedderHealth(ctx, port)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("embedder did not serve on port %d within %s: %w", port, timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
