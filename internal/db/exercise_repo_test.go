package db

import (
	"context"
	"strings"
	"testing"
)

func TestInsertExerciseResultPersistsArtifactEvidence(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	if err := InsertExerciseResult(ctx, store, ExerciseResultRow{
		ID:               "row-artifact",
		RunID:            "run-artifact",
		Model:            "model-a",
		IntentClass:      "CODING",
		Complexity:       "simple",
		Prompt:           "write code",
		Content:          "```go\nfunc reverseString(s string) string { return s }\n```",
		Quality:          0.4,
		LatencyMs:        100,
		ArtifactEvidence: `{"artifact_found":true,"syntax_check":"passed"}`,
		Passed:           false,
	}); err != nil {
		t.Fatalf("InsertExerciseResult: %v", err)
	}

	var raw string
	if err := store.QueryRowContext(ctx, `SELECT COALESCE(artifact_evidence_json, '') FROM exercise_results WHERE id = ?`, "row-artifact").Scan(&raw); err != nil {
		t.Fatalf("query artifact evidence: %v", err)
	}
	if !strings.Contains(raw, `"artifact_found":true`) || !strings.Contains(raw, `"syntax_check":"passed"`) {
		t.Fatalf("artifact evidence not persisted: %q", raw)
	}
}

func TestExerciseScorecard_IncludesModelAttributableLatency(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	if err := InsertBaselineRun(ctx, store, BaselineRunRow{
		RunID:      "run-latency",
		Initiator:  "test",
		Status:     "completed",
		ModelCount: 1,
		Models:     []string{"model-a"},
		Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	if err := InsertExerciseResult(ctx, store, ExerciseResultRow{
		ID:           "row-1",
		RunID:        "run-latency",
		Model:        "model-a",
		IntentClass:  "EXECUTION",
		Complexity:   "trivial",
		Prompt:       "p1",
		Content:      "ok",
		Quality:      0.9,
		LatencyMs:    1000,
		PhaseTimings: `{"total_ms":1000,"model_inference_ms":250}`,
		Passed:       true,
	}); err != nil {
		t.Fatalf("InsertExerciseResult row-1: %v", err)
	}
	if err := InsertExerciseResult(ctx, store, ExerciseResultRow{
		ID:           "row-2",
		RunID:        "run-latency",
		Model:        "model-a",
		IntentClass:  "EXECUTION",
		Complexity:   "simple",
		Prompt:       "p2",
		Content:      "ok",
		Quality:      0.7,
		LatencyMs:    2000,
		PhaseTimings: `{"total_ms":2000,"model_inference_ms":750}`,
		Passed:       true,
	}); err != nil {
		t.Fatalf("InsertExerciseResult row-2: %v", err)
	}

	entries := ExerciseScorecard(ctx, store)
	if len(entries) != 1 {
		t.Fatalf("scorecard entries = %d, want 1: %#v", len(entries), entries)
	}
	if entries[0].AvgLatencyMs != 500 {
		t.Fatalf("avg latency = %d, want model-attributable 500", entries[0].AvgLatencyMs)
	}
}

func TestExerciseScorecard_PartialIntentRunPreservesOtherIntentEvidence(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	for _, runID := range []string{"run-full", "run-delegation"} {
		if err := InsertBaselineRun(ctx, store, BaselineRunRow{
			RunID:      runID,
			Initiator:  "test",
			Status:     "completed",
			ModelCount: 1,
			Models:     []string{"model-a"},
			Iterations: 1,
		}); err != nil {
			t.Fatalf("InsertBaselineRun %s: %v", runID, err)
		}
	}

	rows := []ExerciseResultRow{
		{ID: "row-full-exec", RunID: "run-full", Model: "model-a", IntentClass: "EXECUTION", Complexity: "trivial", Prompt: "p", Content: "exec", Quality: 0.9, LatencyMs: 100, Passed: true},
		{ID: "row-full-deleg", RunID: "run-full", Model: "model-a", IntentClass: "DELEGATION", Complexity: "trivial", Prompt: "p", Content: "deleg-old", Quality: 0.5, LatencyMs: 200, Passed: true},
		{ID: "row-new-deleg", RunID: "run-delegation", Model: "model-a", IntentClass: "DELEGATION", Complexity: "trivial", Prompt: "p", Content: "deleg-new", Quality: 0.8, LatencyMs: 300, Passed: true},
	}
	for _, row := range rows {
		if err := InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	entries := ExerciseScorecard(ctx, store)
	if len(entries) != 2 {
		t.Fatalf("scorecard entries = %d, want 2: %#v", len(entries), entries)
	}
	qualities := map[string]float64{}
	for _, entry := range entries {
		qualities[entry.IntentClass] = entry.AvgQuality
	}
	if qualities["EXECUTION"] != 0.9 {
		t.Fatalf("execution quality = %.2f, want historical 0.90", qualities["EXECUTION"])
	}
	if qualities["DELEGATION"] != 0.8 {
		t.Fatalf("delegation quality = %.2f, want fresh 0.80", qualities["DELEGATION"])
	}
}

func TestExerciseScorecard_ExcludesValidityOnlyFailures(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	for _, runID := range []string{"run-valid", "run-invalid"} {
		if err := InsertBaselineRun(ctx, store, BaselineRunRow{
			RunID:      runID,
			Initiator:  "test",
			Status:     "completed",
			ModelCount: 1,
			Models:     []string{"model-a"},
			Iterations: 1,
		}); err != nil {
			t.Fatalf("InsertBaselineRun %s: %v", runID, err)
		}
	}

	rows := []ExerciseResultRow{
		{ID: "row-valid", RunID: "run-valid", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Content: "4", Quality: 0.9, LatencyMs: 100, Passed: true, ResultClass: "clean_pass"},
		{ID: "row-invalid", RunID: "run-invalid", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 200, Passed: false, ResultClass: "transport_error", ErrorMsg: "API error: internal error"},
		{ID: "row-legacy-invalid", RunID: "run-invalid", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 250, Passed: false, ErrorMsg: "API error: internal error"},
		{ID: "row-provider-server", RunID: "run-invalid", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 260, Passed: false, ResultClass: "provider_server_error", ErrorMsg: "API error: internal error"},
		{ID: "row-invalid-request", RunID: "run-invalid", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 270, Passed: false, ResultClass: "invalid_request", ErrorMsg: "bad request"},
		{ID: "row-runner-failure", RunID: "run-invalid", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 280, Passed: false, ResultClass: "runner_failure", ErrorMsg: "runner process exited"},
		{ID: "row-empty", RunID: "run-invalid", Model: "model-a", IntentClass: "MEMORY_RECALL", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 300, Passed: false, ResultClass: "empty_response"},
	}
	for _, row := range rows {
		if err := InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	entries := ExerciseScorecard(ctx, store)
	qualities := map[string]float64{}
	counts := map[string]int{}
	for _, entry := range entries {
		qualities[entry.IntentClass] = entry.AvgQuality
		counts[entry.IntentClass] = entry.Count
	}
	if qualities["TOOL_USE"] != 0.9 {
		t.Fatalf("tool-use quality = %.2f, want previous valid 0.90 after latest transport-only run", qualities["TOOL_USE"])
	}
	if counts["TOOL_USE"] != 1 {
		t.Fatalf("tool-use count = %d, want transport row excluded", counts["TOOL_USE"])
	}
	if _, ok := qualities["MEMORY_RECALL"]; !ok {
		t.Fatalf("empty response should remain zero-quality efficacy evidence: %#v", entries)
	}
	if qualities["MEMORY_RECALL"] != 0 {
		t.Fatalf("memory-recall quality = %.2f, want empty response zero", qualities["MEMORY_RECALL"])
	}
}

func TestExerciseScorecard_ExcludesLegacyBlankZeroFailures(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	for _, runID := range []string{"run-current-transport", "run-legacy-blank", "run-explicit-empty"} {
		if err := InsertBaselineRun(ctx, store, BaselineRunRow{
			RunID:      runID,
			Initiator:  "test",
			Status:     "completed",
			ModelCount: 1,
			Models:     []string{"ollama/broken", "model-empty"},
			Iterations: 1,
		}); err != nil {
			t.Fatalf("InsertBaselineRun %s: %v", runID, err)
		}
	}

	rows := []ExerciseResultRow{
		{ID: "row-current-transport", RunID: "run-current-transport", Model: "ollama/broken", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 120, Passed: false, ResultClass: "transport_error", ErrorMsg: "API error: internal error"},
		{ID: "row-legacy-blank", RunID: "run-legacy-blank", Model: "ollama/broken", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 130, Passed: false},
		{ID: "row-explicit-empty", RunID: "run-explicit-empty", Model: "model-empty", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Quality: 0, LatencyMs: 140, Passed: false, ResultClass: "empty_response"},
	}
	for _, row := range rows {
		if err := InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	entries := ExerciseScorecard(ctx, store)
	seen := map[string]ExerciseScorecardEntry{}
	for _, entry := range entries {
		seen[entry.Model+"|"+entry.IntentClass] = entry
	}
	if _, ok := seen["ollama/broken|TOOL_USE"]; ok {
		t.Fatalf("legacy blank-zero failures should not be resurrected as model efficacy evidence: %#v", entries)
	}
	if entry, ok := seen["model-empty|TOOL_USE"]; !ok {
		t.Fatalf("explicit empty_response should remain model efficacy evidence: %#v", entries)
	} else if entry.AvgQuality != 0 || entry.Count != 1 {
		t.Fatalf("explicit empty_response entry = %#v, want zero-quality count 1", entry)
	}
}

func TestExerciseScorecard_DoesNotBlendAcrossGitRevisions(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	// An OLD-binary run exercised CODING; a NEWER-binary run exercised TOOL_USE
	// for the same model. Without a single-revision filter, the scorecard would
	// compose a CODING row from revA with a TOOL_USE row from revB — a model
	// profile that never existed on one code version.
	if err := InsertBaselineRun(ctx, store, BaselineRunRow{
		RunID: "run-old", Initiator: "test", Status: "completed",
		ModelCount: 1, Models: []string{"model-a"}, Iterations: 1,
		GitRevision: "revA", StartedAt: "2026-06-01T00:00:00Z",
	}); err != nil {
		t.Fatalf("InsertBaselineRun run-old: %v", err)
	}
	if err := InsertBaselineRun(ctx, store, BaselineRunRow{
		RunID: "run-new", Initiator: "test", Status: "completed",
		ModelCount: 1, Models: []string{"model-a"}, Iterations: 1,
		GitRevision: "revB", StartedAt: "2026-06-15T00:00:00Z",
	}); err != nil {
		t.Fatalf("InsertBaselineRun run-new: %v", err)
	}

	rows := []ExerciseResultRow{
		{ID: "row-old-coding", RunID: "run-old", Model: "model-a", IntentClass: "CODING", Complexity: "trivial", Prompt: "p", Content: "ok", Quality: 0.4, LatencyMs: 100, Passed: false},
		{ID: "row-old-tooluse", RunID: "run-old", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Content: "ok", Quality: 0.3, LatencyMs: 100, Passed: false},
		{ID: "row-new-tooluse", RunID: "run-new", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Content: "ok", Quality: 0.9, LatencyMs: 100, Passed: true},
	}
	for _, row := range rows {
		if err := InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	entries := ExerciseScorecard(ctx, store)
	byIntent := map[string]ExerciseScorecardEntry{}
	for _, e := range entries {
		byIntent[e.IntentClass] = e
	}

	// The most-recent revision present is revB. revB only exercised TOOL_USE, so
	// the scorecard must surface ONLY the revB TOOL_USE row and must NOT carry
	// the revA CODING row into the same composite.
	if _, ok := byIntent["CODING"]; ok {
		t.Fatalf("scorecard blended a CODING row from an older git revision: %#v", entries)
	}
	tu, ok := byIntent["TOOL_USE"]
	if !ok {
		t.Fatalf("scorecard dropped the latest-revision TOOL_USE row: %#v", entries)
	}
	if tu.AvgQuality != 0.9 {
		t.Fatalf("TOOL_USE quality = %.2f, want latest-revision 0.90 (not blended with revA)", tu.AvgQuality)
	}
}

func TestExerciseScorecard_NoGitRevisionRemainsUnfiltered(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	// Legacy runs predate git_revision capture (empty). The single-revision
	// filter must be a no-op in that case so historical evidence is preserved.
	for _, runID := range []string{"run-legacy-1", "run-legacy-2"} {
		if err := InsertBaselineRun(ctx, store, BaselineRunRow{
			RunID: runID, Initiator: "test", Status: "completed",
			ModelCount: 1, Models: []string{"model-a"}, Iterations: 1,
		}); err != nil {
			t.Fatalf("InsertBaselineRun %s: %v", runID, err)
		}
	}
	rows := []ExerciseResultRow{
		{ID: "row-legacy-coding", RunID: "run-legacy-1", Model: "model-a", IntentClass: "CODING", Complexity: "trivial", Prompt: "p", Content: "ok", Quality: 0.5, LatencyMs: 100, Passed: true},
		{ID: "row-legacy-tooluse", RunID: "run-legacy-2", Model: "model-a", IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Content: "ok", Quality: 0.7, LatencyMs: 100, Passed: true},
	}
	for _, row := range rows {
		if err := InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	entries := ExerciseScorecard(ctx, store)
	if len(entries) != 2 {
		t.Fatalf("legacy (no git_revision) scorecard entries = %d, want 2: %#v", len(entries), entries)
	}
}

func TestExerciseEvidenceCountByModel_IgnoresAllZeroPlaceholders(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	if err := InsertBaselineRun(ctx, store, BaselineRunRow{
		RunID:      "run-placeholder",
		Initiator:  "test",
		Status:     "completed",
		ModelCount: 2,
		Models:     []string{"model-placeholder", "model-evidence"},
		Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	rows := []ExerciseResultRow{
		{
			ID:          "row-placeholder",
			RunID:       "run-placeholder",
			Model:       "model-placeholder",
			IntentClass: "TOOL_USE",
			Complexity:  "trivial",
			Prompt:      "p",
		},
		{
			ID:          "row-classified-zero",
			RunID:       "run-placeholder",
			Model:       "model-evidence",
			IntentClass: "MEMORY_RECALL",
			Complexity:  "trivial",
			Prompt:      "p",
			ResultClass: "empty_response",
		},
	}
	for _, row := range rows {
		if err := InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	counts := ExerciseEvidenceCountByModel(ctx, store)
	if counts["model-placeholder"] != 0 {
		t.Fatalf("placeholder evidence count = %d, want 0", counts["model-placeholder"])
	}
	if counts["model-evidence"] != 1 {
		t.Fatalf("classified zero-quality evidence count = %d, want 1", counts["model-evidence"])
	}
}

// TestExerciseScorecard_SingleModelExerciseDoesNotHideOthers is the regression for
// the reported bug: exercising ONE model wiped all other benchmark results from the
// comparison. Cause was a GLOBAL single-revision pin (the most-recent run's revision
// for all models); a single-model exercise at a new revision orphaned every other
// model. The per-model pin must keep each model at its own latest revision.
func TestExerciseScorecard_SingleModelExerciseDoesNotHideOthers(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	// model-a benchmarked at an OLDER revision; model-b later exercised ALONE at a NEWER one.
	if err := InsertBaselineRun(ctx, store, BaselineRunRow{
		RunID: "run-a", Initiator: "test", Status: "completed",
		ModelCount: 1, Models: []string{"model-a"}, Iterations: 1,
		GitRevision: "revOLD", StartedAt: "2026-06-01T00:00:00Z",
	}); err != nil {
		t.Fatalf("InsertBaselineRun run-a: %v", err)
	}
	if err := InsertBaselineRun(ctx, store, BaselineRunRow{
		RunID: "run-b", Initiator: "test", Status: "completed",
		ModelCount: 1, Models: []string{"model-b"}, Iterations: 1,
		GitRevision: "revNEW", StartedAt: "2026-06-20T00:00:00Z",
	}); err != nil {
		t.Fatalf("InsertBaselineRun run-b: %v", err)
	}
	for _, row := range []ExerciseResultRow{
		{ID: "a-coding", RunID: "run-a", Model: "model-a", IntentClass: "CODING", Complexity: "trivial", Prompt: "p", Content: "ok", Quality: 0.5, LatencyMs: 100, Passed: true},
		{ID: "b-coding", RunID: "run-b", Model: "model-b", IntentClass: "CODING", Complexity: "trivial", Prompt: "p", Content: "ok", Quality: 0.7, LatencyMs: 100, Passed: true},
	} {
		if err := InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	models := map[string]bool{}
	for _, e := range ExerciseScorecard(ctx, store) {
		models[e.Model] = true
	}
	if !models["model-a"] {
		t.Fatalf("model-a (older revision) was hidden by exercising model-b at a newer revision")
	}
	if !models["model-b"] {
		t.Fatalf("model-b missing from scorecard")
	}
}

// TestExerciseScorecard_ExcludesAccessFailures pins the fix for the "unreachable
// model reads as F 0%" wart: a model whose only evidence is access failures
// (auth/credit/circuit — not quality verdicts) must be EXCLUDED from the scorecard
// (shows "not measured"), while a real quality-assessed result is included.
func TestExerciseScorecard_ExcludesAccessFailures(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()
	if err := InsertBaselineRun(ctx, store, BaselineRunRow{
		RunID: "run-access", Initiator: "test", Status: "completed",
		ModelCount: 2, Models: []string{"prov/unreachable", "prov/real"}, Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	mk := func(id, model, rc string, q float64, passed bool) {
		t.Helper()
		if err := InsertExerciseResult(ctx, store, ExerciseResultRow{
			ID: id, RunID: "run-access", Model: model, IntentClass: "CODING",
			Complexity: "simple", Prompt: "p", Quality: q, LatencyMs: 10,
			ResultClass: rc, Passed: passed,
		}); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", id, err)
		}
	}
	mk("a1", "prov/unreachable", "provider_authentication_failure", 0, false)
	mk("a2", "prov/unreachable", "provider_credit_exhausted", 0, false)
	mk("r1", "prov/real", "clean_pass", 0.9, true)

	models := map[string]bool{}
	for _, e := range ExerciseScorecard(ctx, store) {
		models[e.Model] = true
	}
	if models["prov/unreachable"] {
		t.Error("a model with only access failures (auth/credit) must be excluded, not graded F 0%")
	}
	if !models["prov/real"] {
		t.Error("a quality-assessed model must be present in the scorecard")
	}
}
