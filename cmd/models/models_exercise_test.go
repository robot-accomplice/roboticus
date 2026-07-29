package models

// Code organization: test file split by responsibility (~500-line cap).

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func TestResetExerciseScorecardClearsAliasModelRows(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "reset-alias.db"))
	if err != nil {
		t.Fatalf("open temp db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{RunID: "run-a", Models: []string{"ollama/phi4-mini:latest"}, Status: "completed"}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	if err := db.InsertExerciseResult(ctx, store, db.ExerciseResultRow{
		ID: "row-a", RunID: "run-a", Model: "ollama/phi4-mini:latest", IntentClass: "EXECUTION", Complexity: "trivial", Prompt: "a",
	}); err != nil {
		t.Fatalf("InsertExerciseResult: %v", err)
	}

	cleared, err := resetExerciseScorecard(ctx, store, "ollama/phi4-mini")
	if err != nil {
		t.Fatalf("resetExerciseScorecard(alias): %v", err)
	}
	if cleared != 1 {
		t.Fatalf("cleared = %d, want 1", cleared)
	}
}

func TestResetExerciseScorecardClearsModelRows(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "reset-scorecard.db"))
	if err != nil {
		t.Fatalf("open temp db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{RunID: "run-a", Models: []string{"model-a"}, Status: "completed"}); err != nil {
		t.Fatalf("InsertBaselineRun run-a: %v", err)
	}
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{RunID: "run-b", Models: []string{"model-b"}, Status: "completed"}); err != nil {
		t.Fatalf("InsertBaselineRun run-b: %v", err)
	}
	for _, row := range []db.ExerciseResultRow{
		{ID: "row-a", RunID: "run-a", Model: "model-a", IntentClass: "EXECUTION", Complexity: "trivial", Prompt: "a"},
		{ID: "row-b", RunID: "run-b", Model: "model-b", IntentClass: "EXECUTION", Complexity: "trivial", Prompt: "b"},
	} {
		if err := db.InsertExerciseResult(ctx, store, row); err != nil {
			t.Fatalf("InsertExerciseResult %s: %v", row.ID, err)
		}
	}

	cleared, err := resetExerciseScorecard(ctx, store, "model-a")
	if err != nil {
		t.Fatalf("resetExerciseScorecard(model-a): %v", err)
	}
	if cleared != 1 {
		t.Fatalf("cleared = %d, want 1", cleared)
	}
	var remaining int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM exercise_results WHERE model = 'model-b'`).Scan(&remaining); err != nil {
		t.Fatalf("count model-b rows: %v", err)
	}
	if remaining != 1 {
		t.Fatalf("remaining model-b rows = %d, want 1", remaining)
	}
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM baseline_runs WHERE run_id = 'run-a'`).Scan(&remaining); err != nil {
		t.Fatalf("count run-a rows: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("orphaned run-a baseline rows = %d, want 0", remaining)
	}
}

func TestConfirmBenchmarkQuiescedEnvironment_AssumeQuiesced(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)

	if err := confirmBenchmarkQuiescedEnvironment(cmd, true); err != nil {
		t.Fatalf("confirmBenchmarkQuiescedEnvironment: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "Resource contention warning") {
		t.Fatalf("missing contention warning: %q", got)
	}
	if !strings.Contains(got, "▌ Resource contention warning") {
		t.Fatalf("missing benchmark section title styling: %q", got)
	}
	if !strings.Contains(got, "Local models") || !strings.Contains(got, "materially lower measured quality") {
		t.Fatalf("missing local model contention warning: %q", got)
	}
	if !strings.Contains(got, "continuing without interactive confirmation") {
		t.Fatalf("missing assume-quiesced continuation: %q", got)
	}
}

func TestFormatExerciseFailureDetail_ProviderTimeoutShowsBudget(t *testing.T) {
	got := formatExerciseFailureDetail(llm.PromptOutcome{
		OutcomeClass:    llm.ExerciseOutcomeProviderTimeout,
		PromptTimeoutMs: int64((90 * time.Second) / time.Millisecond),
		Err:             errors.New("API error: internal error"),
	})
	if !strings.Contains(got, "1m30s") {
		t.Fatalf("timeout detail = %q, want timeout budget", got)
	}
	if strings.Contains(got, "internal error") {
		t.Fatalf("timeout detail leaked raw provider text: %q", got)
	}
}

func TestFormatExerciseModelPlanLineShowsBaseTimeout(t *testing.T) {
	cfg := testModelsConfig("ollama/phi4-reasoning:14b", nil)
	cfg.Providers["ollama"] = core.ProviderConfig{IsLocal: true}
	line := formatExerciseModelPlanLine(&cfg, exerciseModelPlan{
		Model:         "ollama/phi4-reasoning:14b",
		PromptFilters: []string{"EXECUTION:C0", "MEMORY_RECALL:C0"},
	})
	if !strings.Contains(line, "local") {
		t.Fatalf("plan line = %q, want local provider label", line)
	}
	if !strings.Contains(line, "     2") {
		t.Fatalf("plan line = %q, want row count", line)
	}
	if !strings.Contains(line, "5m0s") {
		t.Fatalf("plan line = %q, want resolved local base timeout", line)
	}
}

func TestFormatExerciseModelPlanHeader(t *testing.T) {
	header := formatExerciseModelPlanHeader()
	for _, want := range []string{"MODEL", "ROUTE", "ROWS", "BASE TIMEOUT"} {
		if !strings.Contains(header, want) {
			t.Fatalf("plan header = %q, want %q", header, want)
		}
	}
	separator := formatExerciseModelPlanSeparator()
	if !strings.HasPrefix(separator, benchmarkFieldIndent+"──") {
		t.Fatalf("plan separator = %q, want indented rule", separator)
	}
	cfg := testModelsConfig("openrouter/openai/gpt-4o-mini", nil)
	cfg.Providers["openrouter"] = core.ProviderConfig{IsLocal: false}
	line := formatExerciseModelPlanLine(&cfg, exerciseModelPlan{
		Model:         "openrouter/openai/gpt-4o-mini",
		PromptFilters: []string{"EXECUTION:C0"},
	})
	if strings.Index(header, "ROUTE") != strings.Index(line, "cloud") {
		t.Fatalf("route column not aligned:\n%q\n%q", header, line)
	}
	if !strings.Contains(line, "     1  2m0s") {
		t.Fatalf("row-count/base-timeout columns not rendered:\n%q", line)
	}
}

func TestFormatExerciseTimeoutScaleExplainsWarmupAndComplexity(t *testing.T) {
	got := formatExerciseTimeoutScale()
	for _, want := range []string{"C0/C1 base", "C2 1.5", "C3 2", "C4 2.5", "cold warm-up 2", "warm-transition base"} {
		if !strings.Contains(got, want) {
			t.Fatalf("timeout scale = %q, want %q", got, want)
		}
	}
}

func TestFormatOutcomeClassUsesConciseOperatorLabels(t *testing.T) {
	cases := map[llm.ExerciseOutcomeClass]string{
		llm.ExerciseOutcomeProviderTimeout:       "llm timeout",
		llm.ExerciseOutcomeQualityGateFailure:    "quality fail",
		llm.ExerciseOutcomeInvalidRequest:        "bad request",
		llm.ExerciseOutcomeAuthenticationFailure: "auth fail",
		llm.ExerciseOutcomeCircuitOpen:           "circuit open",
	}
	for class, want := range cases {
		if got := formatOutcomeClass(class); got != want {
			t.Fatalf("formatOutcomeClass(%q) = %q, want %q", class, got, want)
		}
	}
}

func TestFormatExerciseFailureDetail_CreditExhaustionPreservesProviderDetail(t *testing.T) {
	got := formatExerciseFailureDetail(llm.PromptOutcome{
		OutcomeClass: llm.ExerciseOutcomeCreditExhausted,
		Err:          errors.New(`API error: provider moonshot returned 500: {"error":{"message":"insufficient balance"}}`),
	})
	if !strings.Contains(got, "insufficient balance") {
		t.Fatalf("credit exhaustion detail = %q, want provider quota detail", got)
	}
	if strings.Contains(got, "internal error") {
		t.Fatalf("credit exhaustion detail should not collapse to internal error: %q", got)
	}
}

func TestFormatExerciseFailureDetail_ProviderSelectionExplainsEligibility(t *testing.T) {
	got := formatExerciseFailureDetail(llm.PromptOutcome{
		OutcomeClass: llm.ExerciseOutcomeProviderSelection,
		Err:          errors.New("llm error: inference failed: llm error: thinking failed: llm error: no providers available"),
	})
	if !strings.Contains(got, "no eligible measured target") {
		t.Fatalf("provider selection detail = %q, want eligibility explanation", got)
	}
	if strings.Contains(got, "llm error") || strings.Contains(got, "transport") {
		t.Fatalf("provider selection detail leaked misleading raw text: %q", got)
	}
}

func TestFormatExerciseFailureDetail_InvalidRequestShowsProviderRejection(t *testing.T) {
	got := formatExerciseFailureDetail(llm.PromptOutcome{
		OutcomeClass: llm.ExerciseOutcomeInvalidRequest,
		Err:          errors.New(`llm error: inference failed: llm error: thinking failed: llm error: all providers failed: llm error: provider ollama returned 400: {"error":{"message":"invalid template: tools are not supported by this model","type":"invalid_request_error"}}`),
	})
	if !strings.Contains(got, "provider ollama returned 400") {
		t.Fatalf("invalid request detail = %q, want provider status", got)
	}
	if !strings.Contains(got, "invalid template") {
		t.Fatalf("invalid request detail = %q, want provider body", got)
	}
	if strings.Contains(got, "all providers failed") || strings.Contains(got, "thinking failed") {
		t.Fatalf("invalid request detail leaked wrapper chain: %q", got)
	}
}

func TestExerciseRunLifecycleHelpers(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exercise.db"))
	if err != nil {
		t.Fatalf("open exercise db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := testModelsConfig("ollama/gemma4", nil)

	runID, err := startExerciseRun(context.Background(), store, cfg, []string{"ollama/gemma4"}, 1, exerciseConfigMap(cfg), "TOOL_USE", "TOOL_USE:C2", "skip")
	if err != nil {
		t.Fatalf("startExerciseRun: %v", err)
	}
	if runID == "" {
		t.Fatal("runID should be generated")
	}
	err = appendExerciseRunResult(context.Background(), store, runID, llm.PromptOutcome{
		Model: "ollama/gemma4",
		Prompt: llm.ExercisePrompt{
			Prompt:     "Say hello.",
			Intent:     llm.IntentConversation,
			Complexity: llm.ComplexitySimple,
		},
		Content:      "hello",
		Quality:      0.9,
		LatencyMs:    1234,
		Passed:       true,
		OutcomeClass: llm.ExerciseOutcomeCleanPass,
	})
	if err != nil {
		t.Fatalf("appendExerciseRunResult: %v", err)
	}
	err = completeExerciseRun(context.Background(), store, cfg, runID, "completed", "", []string{"ollama/gemma4"})
	if err != nil {
		t.Fatalf("completeExerciseRun: %v", err)
	}
	runs := db.ListBaselineRuns(context.Background(), store, 1)
	if len(runs) != 1 {
		t.Fatalf("baseline runs = %d, want 1", len(runs))
	}
	if runs[0].Initiator != "cli" {
		t.Fatalf("initiator = %q, want cli", runs[0].Initiator)
	}
	if runs[0].Notes != "intent filter: TOOL_USE prompt filter: TOOL_USE:C2 warmup: skip" {
		t.Fatalf("notes = %q, want combined filter/warmup note", runs[0].Notes)
	}
	entries := db.ExerciseScorecard(context.Background(), store)
	if len(entries) != 1 || entries[0].Model != "ollama/gemma4" {
		t.Fatalf("scorecard entries = %#v, want persisted ollama/gemma4 result", entries)
	}
}

func TestStartExerciseRun_OmitsNotesWithoutIntentFilter(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "exercise.db"))
	if err != nil {
		t.Fatalf("open exercise db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := testModelsConfig("ollama/gemma4", nil)

	if _, err := startExerciseRun(context.Background(), store, cfg, []string{"ollama/gemma4"}, 1, exerciseConfigMap(cfg), "", "", ""); err != nil {
		t.Fatalf("startExerciseRun: %v", err)
	}
	runs := db.ListBaselineRuns(context.Background(), store, 1)
	if len(runs) != 1 {
		t.Fatalf("baseline runs = %d, want 1", len(runs))
	}
	if runs[0].Notes != "" {
		t.Fatalf("notes = %q, want empty", runs[0].Notes)
	}
}

func TestCurrentGitRevision_TrimsOutput(t *testing.T) {
	rev := currentGitRevision()
	if strings.Contains(rev, "\n") {
		t.Fatalf("git revision contains newline: %q", rev)
	}
}

func TestFormatExercisePreviewSingleLineSafe(t *testing.T) {
	raw := "\x1b[31m**C**\x1b[0m\n\n```c\nvoid reverse(char *s) {\n\tif (!s) return;\r\n}\n```"

	preview := formatExercisePreview(raw, 80)

	for _, forbidden := range []string{"\n", "\r", "\t", "\x1b", "```"} {
		if strings.Contains(preview, forbidden) {
			t.Fatalf("preview contains forbidden sequence %q: %q", forbidden, preview)
		}
	}
	if !strings.Contains(preview, "void reverse") {
		t.Fatalf("preview lost useful content: %q", preview)
	}
	if len([]rune(preview)) > 83 {
		t.Fatalf("preview was not bounded: %d runes in %q", len([]rune(preview)), preview)
	}
}

func TestFormatExercisePreviewRendersChatRoleTokenAsLabel(t *testing.T) {
	oldColor := viper.GetString("color")
	viper.Set("color", "never")
	t.Cleanup(func() { viper.Set("color", oldColor) })

	preview := formatExercisePreview("<|assistant|>Hey there!", 80)
	if preview != "assistant: Hey there!" {
		t.Fatalf("preview = %q, want role label", preview)
	}
}

// #9: the exercise buffer must flush not only by COUNT (16, for db-contention) but
// also by TIME, so a crash during a slow local run (rows ~30-60s apart) loses ~one
// row, not a full 15-row batch — without per-row locking on a fast cloud burst.
func TestShouldFlushExerciseBuf(t *testing.T) {
	cases := []struct {
		name  string
		n     int
		since time.Duration
		want  bool
	}{
		{"empty never flushes", 0, time.Hour, false},
		{"count trigger regardless of time", exerciseResultBatchSize, 0, true},
		{"over count", exerciseResultBatchSize + 5, 0, true},
		{"time trigger under count", 1, exerciseResultFlushInterval, true},
		{"fresh partial batch waits", 3, exerciseResultFlushInterval / 2, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldFlushExerciseBuf(tc.n, tc.since); got != tc.want {
				t.Fatalf("shouldFlushExerciseBuf(%d, %v) = %v, want %v", tc.n, tc.since, got, tc.want)
			}
		})
	}
}

// churn: multi-pass ReAct turns (calls>1, no retries) are legitimate reasoning and
// must NOT count as wasted; only guard/verifier/fallback/replay re-calls are churn.
func TestComputeChurn(t *testing.T) {
	rows := []churnTurnRow{
		{turnID: "aaaa1111", modelCalls: 3},                                            // 3 legit passes, 0 wasted
		{turnID: "bbbb2222", modelCalls: 4, guardRetries: 1, fallbacks: 1},             // 2 wasted
		{turnID: "cccc3333", modelCalls: 2, verifierRetries: 1, replaySuppressions: 2}, // 3 wasted
	}
	r := computeChurn("sess-1", rows)
	if r.turns != 3 || r.totalCalls != 9 {
		t.Fatalf("turns/totalCalls = %d/%d, want 3/9", r.turns, r.totalCalls)
	}
	if r.wastedCalls != 5 {
		t.Fatalf("wastedCalls = %d, want 5 (0+2+3); legit multi-pass must not count", r.wastedCalls)
	}
	if r.guardRetries != 1 || r.verifierRt != 1 || r.fallbacks != 1 || r.replaySupp != 2 {
		t.Fatalf("cause breakdown wrong: %+v", r)
	}
	if got := r.churnRatio(); got < 0.55 || got > 0.56 {
		t.Fatalf("churnRatio = %.4f, want 5/9 ~= 0.5556", got)
	}
	// A clean session (all legit passes) is 0% churn.
	clean := computeChurn("s", []churnTurnRow{{modelCalls: 3}, {modelCalls: 1}})
	if clean.wastedCalls != 0 || clean.churnRatio() != 0 {
		t.Fatalf("clean session must be 0%% churn, got wasted=%d ratio=%.2f", clean.wastedCalls, clean.churnRatio())
	}
}

// Rendering must be part of the run's recorded identity.
//
// Encodes WHY: a run drawing its progress table and 120ms activity line to a
// terminal is doing work a redirected run is not, and on a loaded host that
// drawing competes with the inference being timed. Two runs of the same model
// under different display modes are NOT the same measurement, so they must not
// share a config fingerprint and be compared as if they were. A co-resident
// session hit the same class from the other side: an emulator that looked
// memory-starved was bottlenecked on software rendering into a host window, and
// going headless took a capture from over 90s to 1.95s on identical load.
func TestExerciseConfigMap_RecordsRenderingMode(t *testing.T) {
	cfg := core.DefaultConfig()
	got := exerciseConfigMap(cfg)

	val, ok := got["exercise_rendering_to_terminal"]
	if !ok {
		t.Fatal("the run config records no rendering mode; a drawn run and a piped run " +
			"would be indistinguishable when their latencies are compared")
	}
	if _, isBool := val.(bool); !isBool {
		t.Fatalf("rendering mode = %T, want bool", val)
	}

	// It must MOVE the fingerprint, or recording it changes nothing.
	drawn := map[string]any{"exercise_rendering_to_terminal": true}
	piped := map[string]any{"exercise_rendering_to_terminal": false}
	if exerciseConfigFingerprint(drawn) == exerciseConfigFingerprint(piped) {
		t.Fatal("display mode does not affect the config fingerprint, so an interactive run " +
			"and a redirected one still compare as identical conditions")
	}
}
