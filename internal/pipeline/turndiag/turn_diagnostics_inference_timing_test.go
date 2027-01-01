package turndiag

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/testutil"
)

// Rule-14 instrumentation: a latency RCA must be answerable from recorded state.
// Per-inference timing lives in model_attempt_finished events, but a turn that
// re-prefills an uncached tool-schema prefix on EVERY inference call (the KV-cache
// -miss signature: multiple attempts, each with a large tokens_in and a high
// latency_ms) is invisible at the turn level until those events are summed. This
// test pins that aggregation: total inference wall-time, the worst single attempt,
// and prompt/decode token totals — the exact fingerprint that distinguishes a
// cache MISS (high latency per large-prompt attempt) from a cache HIT (cheap
// repeat prefill). Without it, "why did this local turn take 54s" needs a bespoke
// details_json query every time.
func TestSnapshotForFlush_AggregatesInferenceTiming(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-prefill", "api")

	// Two inference attempts on the bundled local host, each re-evaluating the same
	// ~3900-token tool-schema prefix uncached (~25s prompt-eval) for a tiny answer.
	// This is the measured no-tool-turn shape: primary call + LittleLamb backstop.
	for i := 0; i < 2; i++ {
		dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
			"provider": "bundled-llama.cpp", "model": "Qwen2.5-7B-Instruct-Q4_K_M.gguf",
		})
		dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now(), "", map[string]any{
			"provider":   "bundled-llama.cpp",
			"model":      "Qwen2.5-7B-Instruct-Q4_K_M.gguf",
			"tokens_in":  3900,
			"tokens_out": 20,
			"latency_ms": int64(25000),
		})
	}

	summary, _, ok := dr.SnapshotForFlush("degraded")
	if !ok {
		t.Fatal("SnapshotForFlush returned ok=false")
	}
	if summary.TotalInferenceMs != 50000 {
		t.Errorf("TotalInferenceMs = %d, want 50000 (sum of both attempts' latency)", summary.TotalInferenceMs)
	}
	if summary.MaxAttemptMs != 25000 {
		t.Errorf("MaxAttemptMs = %d, want 25000 (worst single re-prefill)", summary.MaxAttemptMs)
	}
	if summary.PromptTokensTotal != 7800 {
		t.Errorf("PromptTokensTotal = %d, want 7800 (3900 re-sent per attempt = cache-miss fingerprint)", summary.PromptTokensTotal)
	}
	if summary.DecodeTokensTotal != 40 {
		t.Errorf("DecodeTokensTotal = %d, want 40", summary.DecodeTokensTotal)
	}
}

// End-to-end: the aggregated timing must survive the DB write path (INSERT column/
// placeholder alignment) and the 084 migration, so the reproduce run and future RCAs
// can read the cache-miss fingerprint straight from turn_diagnostics.
func TestStoreTurnDiagnostics_PersistsInferenceTiming(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-prefill-db", "api")
	dr.SetSummaryField("final_provider", "bundled-llama.cpp")
	dr.SetSummaryField("final_model", "Qwen2.5-7B-Instruct-Q4_K_M.gguf")
	for i := 0; i < 2; i++ {
		dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now(), "", map[string]any{
			"tokens_in": 3900, "tokens_out": 20, "latency_ms": int64(25000),
		})
	}
	sink.Flush(context.Background(), dr)

	var totalInf, maxAttempt, promptTok, decodeTok int64
	err := store.QueryRowContext(context.Background(),
		`SELECT total_inference_ms, max_attempt_ms, prompt_tokens_total, decode_tokens_total
		   FROM turn_diagnostics WHERE turn_id = ?`, "turn-prefill-db").
		Scan(&totalInf, &maxAttempt, &promptTok, &decodeTok)
	if err != nil {
		t.Fatalf("read back turn_diagnostics: %v", err)
	}
	if totalInf != 50000 || maxAttempt != 25000 || promptTok != 7800 || decodeTok != 40 {
		t.Errorf("persisted timing = (total=%d max=%d prompt=%d decode=%d), want (50000 25000 7800 40)",
			totalInf, maxAttempt, promptTok, decodeTok)
	}
}

// A FAILED attempt's time is still MODEL time. Framework latency is derived as total minus
// inference, so an attempt that contributes zero inference is silently billed to the framework --
// which reads as "our code was slow" when the model spent the time and then errored.
//
// Measured (KOP-93 (#326) baseline-primary, 2026-08-08): a 157.7s attempt ending in a provider 400 made its
// turn read 60.3% framework-bound while the framework spent ~1s of it; 173s across the run. The
// cause was a name split -- the success path records `latency_ms`, the failure path recorded only
// `elapsed_ms`, and the aggregator reads `latency_ms`. Same class as e6753b01, which fixed it for
// calls killed in flight. It matters more now that the soak gates on framework-attributable
// latency: without this, a turn fails the gate for the MODEL's failure.
func TestSnapshotForFlush_FailedAttemptCountsAsModelTime(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("sess-2", "turn-failed-attempt", "api")

	dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
		"provider": "bundled-llama.cpp", "model": "Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf",
	})
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now(), "", map[string]any{
		"latency_ms": int64(105000),
	})

	// The failing attempt, as the provider path actually emits it: no latency_ms in details.
	dr.RecordEvent("model_attempt_started", "running", "", "", map[string]any{
		"provider": "bundled-llama.cpp", "model": "Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf",
	})
	dr.RecordTimedEvent("model_attempt_finished", "error", "", "", time.Now().Add(-157*time.Second), "",
		map[string]any{
			"error": "context capacity exceeded: provider bundled-llama.cpp: 400",
		})

	summary, _, ok := dr.SnapshotForFlush("degraded")
	if !ok {
		t.Fatal("SnapshotForFlush returned ok=false")
	}
	if summary.TotalInferenceMs < 250000 {
		t.Errorf("TotalInferenceMs = %d, want >= 250000: the 157s FAILED attempt is model time too. "+
			"Counting it as zero bills the model's failure to the framework, because framework "+
			"latency is total minus inference.", summary.TotalInferenceMs)
	}
	if summary.MaxAttemptMs < 150000 {
		t.Errorf("MaxAttemptMs = %d, want >= 150000 (the failed attempt was the worst one, and a "+
			"latency RCA that cannot see it looks for the cost in the wrong layer)", summary.MaxAttemptMs)
	}
}
