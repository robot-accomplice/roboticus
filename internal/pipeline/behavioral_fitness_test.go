// Behavioral Fitness Tests — Pipeline Parity with Rust
//
// These tests verify that Go's pipeline follows the same behavioral contract
// as Rust's pipeline. Unlike unit tests that verify *what* happens, fitness
// tests verify *how* it happens — stage ordering, trace annotations, cache
// semantics, guard recording, and delegation tracing.
//
// Each test sends a message through the real pipeline with mocked inference
// and inspects the pipeline_traces table to verify behavioral invariants.
//
// Rust reference: crates/roboticus-pipeline/src/core/ + context/

package pipeline

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/testutil"
)

// ── Trace Extraction Helpers ──────────────────────────────────────────────

// traceRow is a decoded pipeline trace from the DB.
type traceRow struct {
	ID              string
	TurnID          string
	SessionID       string
	Channel         string
	TotalMs         int64
	StagesJSON      string
	ReactTraceJSON  *string
	InferenceParams *string
}

// extractFullTrace queries the latest pipeline trace for a given session.
func extractFullTrace(t *testing.T, store *db.Store, sessionID string) *traceRow {
	t.Helper()
	row := store.QueryRowContext(context.Background(),
		`SELECT id, turn_id, session_id, channel, total_ms, stages_json, react_trace_json, inference_params_json
		 FROM pipeline_traces WHERE session_id = ? ORDER BY rowid DESC LIMIT 1`, sessionID)
	var tr traceRow
	if err := row.Scan(&tr.ID, &tr.TurnID, &tr.SessionID, &tr.Channel, &tr.TotalMs, &tr.StagesJSON, &tr.ReactTraceJSON, &tr.InferenceParams); err != nil {
		t.Fatalf("extractFullTrace: %v", err)
	}
	return &tr
}

// extractSpans parses stages_json into TraceSpan structs.
func extractSpans(t *testing.T, stagesJSON string) []trace.TraceSpan {
	t.Helper()
	var spans []trace.TraceSpan
	if err := json.Unmarshal([]byte(stagesJSON), &spans); err != nil {
		t.Fatalf("extractSpans: %v", err)
	}
	return spans
}

// spanNames returns just the names from a slice of spans.
func spanNames(spans []trace.TraceSpan) []string {
	names := make([]string, len(spans))
	for i, s := range spans {
		names[i] = s.Name
	}
	return names
}

// findSpan returns the first span with the given name, or nil.
func findSpan(spans []trace.TraceSpan, name string) *trace.TraceSpan {
	for i := range spans {
		if spans[i].Name == name {
			return &spans[i]
		}
	}
	return nil
}

// hasAnnotation checks if a span has a metadata key.
func hasAnnotation(span *trace.TraceSpan, key string) bool {
	if span == nil || span.Metadata == nil {
		return false
	}
	_, ok := span.Metadata[key]
	return ok
}

// ── Stage Ordering Fitness Tests ──────────────────────────────────────────
//
// Rust's pipeline executes stages in a strict order. The Go pipeline must
// follow the same order. These tests verify that stage spans appear in the
// correct relative order in the trace.

func TestFitness_StageOrderMatchesRust(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "This is a thoughtful response about Go pipeline architecture and behavioral parity testing"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	// Use API preset for maximum stage coverage.
	cfg := PresetAPI()
	input := Input{Content: "Tell me about pipeline architecture", AgentID: "default", Platform: "test"}
	outcome, err := RunPipeline(context.Background(), pipe, cfg, input)
	if err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)
	names := spanNames(spans)

	// The canonical stage order:
	//   1. validation
	//   2. injection_defense
	//   3. dedup_check (if enabled)
	//   4. session_resolution
	//   5. message_storage
	//   6. decomposition_gate (if enabled)
	//   7. task_synthesis (if enabled)
	//   8. authority_resolution
	//   9. memory_retrieval (if retriever present)
	//  10. delegated_execution (if delegation decided)
	//  11. skill_dispatch
	//  12. shortcut_dispatch
	//  13. cache_check (if enabled)
	//  14. inference
	//
	// Not all stages fire every time (some are conditional), but the ORDER
	// must be preserved. Stages that fire must appear in this relative order.
	orderedStages := []string{
		"validation",
		"injection_defense",
		"dedup_check",
		"session_resolution",
		"message_storage",
		"decomposition_gate",
		"task_synthesis",
		"authority_resolution",
		"skill_dispatch",
		"shortcut_dispatch",
		"cache_check",
		"inference",
	}

	// Build an index map: stage name → position in trace.
	posMap := make(map[string]int)
	for i, name := range names {
		posMap[name] = i
	}

	// Verify relative ordering: for each pair of ordered stages that both
	// appear in the trace, the first must come before the second.
	for i := 0; i < len(orderedStages); i++ {
		posI, okI := posMap[orderedStages[i]]
		if !okI {
			continue
		}
		for j := i + 1; j < len(orderedStages); j++ {
			posJ, okJ := posMap[orderedStages[j]]
			if !okJ {
				continue
			}
			if posI >= posJ {
				t.Errorf("stage ordering violation: %q (pos %d) must come before %q (pos %d); trace: %v",
					orderedStages[i], posI, orderedStages[j], posJ, names)
			}
		}
	}
}

// TestFitness_MandatoryStagesAlwaysFire verifies that certain stages MUST
// fire for every pipeline run, regardless of preset or input.
func TestFitness_MandatoryStagesAlwaysFire(t *testing.T) {
	// These stages are mandatory per Rust's pipeline — they always execute.
	mandatoryStages := []string{
		"validation",
		"injection_defense",
		"session_resolution",
		"message_storage",
		"authority_resolution",
	}

	presets := map[string]Config{
		"API":     PresetAPI(),
		"Channel": PresetChannel("test"),
		"Cron":    PresetCron(),
	}

	for presetName, cfg := range presets {
		t.Run(presetName, func(t *testing.T) {
			store := testutil.TempStore(t)
			pipe := New(PipelineDeps{
				Store:    store,
				Executor: &stubExecutor{response: "This is a substantive fitness test response for behavioral parity verification"},
				BGWorker: testutil.BGWorker(t, 4),
			})

			outcome, err := RunPipeline(context.Background(), pipe, cfg, Input{
				Content: "fitness test mandatory stages",
				AgentID: "default",
			})
			if err != nil {
				t.Fatalf("RunPipeline[%s]: %v", presetName, err)
			}

			pt := extractFullTrace(t, store, outcome.SessionID)
			spans := extractSpans(t, pt.StagesJSON)
			names := spanNames(spans)

			for _, required := range mandatoryStages {
				if !containsStage(names, required) {
					t.Errorf("%s preset missing mandatory stage %q (got: %v)", presetName, required, names)
				}
			}
		})
	}
}

// ── Trace Annotation Fitness Tests ────────────────────────────────────────
//
// Rust records structured annotations under namespace prefixes. These tests
// verify that Go's pipeline produces the same annotation keys.

func TestFitness_SessionAnnotation(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "A well-formed response for annotation verification in pipeline fitness tests"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "annotation test input",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)

	// Session resolution must annotate session_id.
	sessionSpan := findSpan(spans, "session_resolution")
	if sessionSpan == nil {
		t.Fatal("missing session_resolution span")
	}
	if !hasAnnotation(sessionSpan, "session_id") {
		t.Error("session_resolution span missing 'session_id' annotation")
	}
}

func TestFitness_AuthorityAnnotation(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Authority annotation fitness test response with sufficient length for validation"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "authority annotation test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)

	// Authority resolution must annotate authority level.
	authSpan := findSpan(spans, "authority_resolution")
	if authSpan == nil {
		t.Fatal("missing authority_resolution span")
	}
	if !hasAnnotation(authSpan, "authority") {
		t.Error("authority_resolution missing 'authority' annotation")
	}
}

func TestFitness_DecompositionAnnotation(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Decomposition gate fitness test with a thoughtful and substantive response body"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "decomposition annotation test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)

	// Decomposition gate must annotate its decision.
	decompSpan := findSpan(spans, "decomposition_gate")
	if decompSpan == nil {
		t.Fatal("missing decomposition_gate span")
	}
	if !hasAnnotation(decompSpan, "decision") {
		t.Error("decomposition_gate missing 'decision' annotation")
	}
}

func TestFitness_TaskSynthesisAnnotations(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Task synthesis fitness test demonstrates comprehensive pipeline tracing behavior"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "task synthesis annotation test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)

	// Task synthesis must annotate intent, complexity, planned_action, confidence.
	// These are namespaced under TraceNSTaskState ("task_state"). Matches
	// Rust's ns::TASK_STATE constant.
	synthSpan := findSpan(spans, "task_synthesis")
	if synthSpan == nil {
		t.Fatal("missing task_synthesis span")
	}

	expectedAnnotations := []string{
		trace.TraceNSTaskState + ".intent",
		trace.TraceNSTaskState + ".complexity",
		trace.TraceNSTaskState + ".planned_action",
		trace.TraceNSTaskState + ".confidence",
		trace.TraceNSTaskState + ".capability_fit",
		trace.TraceNSTaskState + ".retrieval_needed",
	}
	for _, key := range expectedAnnotations {
		if !hasAnnotation(synthSpan, key) {
			t.Errorf("task_synthesis span missing annotation %q", key)
		}
	}
}

// ── Span Outcome Fitness Tests ────────────────────────────────────────────
//
// Every span must have a valid outcome ("ok", "skipped", "error", etc.).

func TestFitness_AllSpansHaveOutcomes(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Span outcome verification fitness test with a properly formed pipeline response"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "span outcome test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)
	spans := extractSpans(t, pt.StagesJSON)

	validOutcomes := map[string]bool{
		"ok": true, "skipped": true, "error": true,
		"rejected": true, "fallthrough": true, "miss": true,
	}

	for _, span := range spans {
		if span.Outcome == "" {
			t.Errorf("span %q has empty outcome", span.Name)
			continue
		}
		if !validOutcomes[span.Outcome] {
			t.Errorf("span %q has unexpected outcome %q", span.Name, span.Outcome)
		}
	}
}

// ── Cache Fitness Tests ──────────────────────────────────────────────────
//
// Rust's cache has quality guards: minimum length, parroting detection,
// acknowledgement rejection. These tests verify the full round-trip.

func TestFitness_InferenceParamsPersisted(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{
		Store:    store,
		Executor: &stubExecutor{response: "Inference params fitness test with a response that exercises the full pipeline trace persistence path"},
		BGWorker: testutil.BGWorker(t, 4),
	})

	outcome, err := RunPipeline(context.Background(), pipe, PresetAPI(), Input{
		Content: "inference params test",
		AgentID: "default",
	})
	if err != nil {
		t.Fatal(err)
	}

	pt := extractFullTrace(t, store, outcome.SessionID)

	if pt.InferenceParams == nil {
		t.Fatal("inference_params_json should be populated after inference")
	}

	params, err := trace.ParseInferenceParams(*pt.InferenceParams)
	if err != nil {
		t.Fatalf("ParseInferenceParams: %v", err)
	}
	if params == nil {
		t.Fatal("parsed inference params should not be nil")
	}
	if params.ReactTurns <= 0 {
		t.Errorf("ReactTurns should be > 0, got %d", params.ReactTurns)
	}
}
