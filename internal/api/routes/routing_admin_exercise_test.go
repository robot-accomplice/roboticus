package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/hostresources"
	hostsampler "roboticus/internal/hostresources/sampler"
	"roboticus/internal/llm"
	"roboticus/internal/modelsampler"
	"roboticus/internal/modelstate"
	"roboticus/internal/pipeline"
	"roboticus/internal/testutil"
)

func stubResourceSamplerForTest(t *testing.T) {
	t.Helper()
	restore := hostsampler.SetSamplerForTests(func(context.Context) hostresources.Snapshot {
		return hostresources.Snapshot{
			CollectedAt:          "2026-04-20T18:20:00Z",
			CPUPercent:           55.5,
			MemoryAvailableBytes: 9_000_000_000,
			OllamaRSSBytes:       3_000_000_000,
			KoposRSSBytes:        200_000_000,
		}
	})
	t.Cleanup(restore)
}

type recordingTopicNotifier struct {
	topics []string
}

func (r *recordingTopicNotifier) NotifyTopicChanged(topic string) {
	r.topics = append(r.topics, topic)
}

func stubModelStateSamplerForTest(t *testing.T) {
	t.Helper()
	restore := modelsampler.SetSamplerForTests(func(_ context.Context, _ *core.Config, model string) modelstate.Snapshot {
		return modelstate.Snapshot{
			CollectedAt:        "2026-04-20T18:20:00Z",
			Model:              model,
			Provider:           "ollama",
			IsLocal:            true,
			ProviderConfigured: true,
			ProviderReachable:  true,
			ModelAvailable:     true,
			ModelLoaded:        true,
			StateClass:         "ready",
		}
	})
	t.Cleanup(restore)
}

type stubExerciseRunner struct {
	inputs []pipeline.Input
	cfgs   []pipeline.Config
}

func (s *stubExerciseRunner) Run(_ context.Context, cfg pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	s.inputs = append(s.inputs, input)
	s.cfgs = append(s.cfgs, cfg)
	content := "ok"
	if input.Content == llm.WarmupPrompt {
		content = "ready"
	}
	return &pipeline.Outcome{
		SessionID: "sess",
		MessageID: "msg",
		Content:   content,
		Model:     input.ModelOverride,
	}, nil
}

func TestExerciseModel_UsesPipelineOwnedPath(t *testing.T) {
	stubResourceSamplerForTest(t)
	stubModelStateSamplerForTest(t)
	store := testutil.TempStore(t)
	runner := &stubExerciseRunner{}
	cfg := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"ollama": {IsLocal: true},
		},
	}

	handler := ExerciseModel(runner, store, cfg, "ExerciseBot")
	req := httptest.NewRequest(http.MethodPost, "/api/models/exercise", strings.NewReader(`{"model":"ollama/test-model"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got, want := len(runner.inputs), len(llm.ExerciseMatrix)+2; got != want {
		t.Fatalf("pipeline calls = %d, want %d", got, want)
	}
	// The HTTP route cannot say who is calling, so its exercise runs at the configured API
	// authority, never as a control surface.
	for _, c := range runner.cfgs {
		if c.AuthorityMode != pipeline.AuthorityAPIKey {
			t.Fatalf("HTTP exercise ran authority mode %v, want AuthorityAPIKey", c.AuthorityMode)
		}
	}
	for _, in := range runner.inputs {
		if !in.NoEscalate {
			t.Fatalf("expected NoEscalate on every exercise request")
		}
		if in.ModelOverride != "ollama/test-model" {
			t.Fatalf("model override = %q, want ollama/test-model", in.ModelOverride)
		}
		if in.AgentName != "ExerciseBot" {
			t.Fatalf("agent name = %q, want ExerciseBot", in.AgentName)
		}
	}
	body := jsonBody(t, rec)
	if int(body["total"].(float64)) != len(llm.ExerciseMatrix) {
		t.Fatalf("total = %v, want %d", body["total"], len(llm.ExerciseMatrix))
	}
	warmup := body["warmup"].(map[string]any)
	if skipped, _ := warmup["Skipped"].(bool); skipped {
		t.Fatalf("warmup unexpectedly skipped for local model")
	}

	var persisted int
	row := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM exercise_results WHERE model = ?`, "ollama/test-model")
	if err := row.Scan(&persisted); err != nil {
		t.Fatalf("scan exercise_results: %v", err)
	}
	if persisted != len(llm.ExerciseMatrix) {
		t.Fatalf("persisted rows = %d, want %d", persisted, len(llm.ExerciseMatrix))
	}

	var runStatus string
	row = store.QueryRowContext(context.Background(), `SELECT status FROM baseline_runs WHERE run_id = ?`, body["run_id"].(string))
	if err := row.Scan(&runStatus); err != nil {
		t.Fatalf("scan baseline_runs: %v", err)
	}
	if runStatus != "completed" {
		t.Fatalf("baseline run status = %q, want completed", runStatus)
	}
	var (
		startResources   string
		endResources     string
		startModelStates string
		endModelStates   string
		resultStart      string
		resultEnd        string
		resultStateStart string
		resultStateEnd   string
	)
	row = store.QueryRowContext(context.Background(), `SELECT COALESCE(start_resources_json, ''), COALESCE(end_resources_json, ''), COALESCE(start_model_states_json, ''), COALESCE(end_model_states_json, '') FROM baseline_runs WHERE run_id = ?`, body["run_id"].(string))
	if err := row.Scan(&startResources, &endResources, &startModelStates, &endModelStates); err != nil {
		t.Fatalf("scan baseline resource snapshots: %v", err)
	}
	if startResources == "" || endResources == "" || startModelStates == "" || endModelStates == "" {
		t.Fatalf("expected baseline run to persist start/end resource and model-state snapshots")
	}
	row = store.QueryRowContext(context.Background(), `SELECT COALESCE(resource_start_json, ''), COALESCE(resource_end_json, ''), COALESCE(model_state_start_json, ''), COALESCE(model_state_end_json, '') FROM exercise_results WHERE model = ? LIMIT 1`, "ollama/test-model")
	if err := row.Scan(&resultStart, &resultEnd, &resultStateStart, &resultStateEnd); err != nil {
		t.Fatalf("scan exercise snapshots: %v", err)
	}
	if resultStart == "" || resultEnd == "" || resultStateStart == "" || resultStateEnd == "" {
		t.Fatalf("expected exercise results to persist prompt-level resource and model-state snapshots")
	}
}

func TestExerciseModel_SkipsWarmupForCloudModels(t *testing.T) {
	store := testutil.TempStore(t)
	runner := &stubExerciseRunner{}
	cfg := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"openai": {IsLocal: false},
		},
	}

	handler := ExerciseModel(runner, store, cfg, "ExerciseBot")
	req := httptest.NewRequest(http.MethodPost, "/api/models/exercise", strings.NewReader(`{"model":"openai/gpt-4o-mini"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got, want := len(runner.inputs), len(llm.ExerciseMatrix); got != want {
		t.Fatalf("pipeline calls = %d, want %d", got, want)
	}
	body := jsonBody(t, rec)
	warmup := body["warmup"].(map[string]any)
	if skipped, _ := warmup["Skipped"].(bool); !skipped {
		t.Fatalf("warmup should be skipped for cloud model")
	}
}

func TestExerciseModel_FiltersSingleIntent(t *testing.T) {
	store := testutil.TempStore(t)
	runner := &stubExerciseRunner{}
	cfg := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"ollama": {IsLocal: true},
		},
	}

	handler := ExerciseModel(runner, store, cfg, "ExerciseBot")
	req := httptest.NewRequest(http.MethodPost, "/api/models/exercise", strings.NewReader(`{"model":"ollama/test-model","intent_class":"tool_use"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	filteredCount := 0
	for _, prompt := range llm.ExerciseMatrix {
		if prompt.Intent == llm.IntentToolUse {
			filteredCount++
		}
	}
	if got, want := len(runner.inputs), filteredCount+2; got != want {
		t.Fatalf("pipeline calls = %d, want %d", got, want)
	}
	body := jsonBody(t, rec)
	if got := body["intent_class"]; got != "TOOL_USE" {
		t.Fatalf("intent_class = %v, want TOOL_USE", got)
	}
	if int(body["total"].(float64)) != filteredCount {
		t.Fatalf("total = %v, want %d", body["total"], filteredCount)
	}
	var persisted int
	row := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM exercise_results WHERE model = ? AND intent_class = ?`, "ollama/test-model", "TOOL_USE")
	if err := row.Scan(&persisted); err != nil {
		t.Fatalf("scan exercise_results: %v", err)
	}
	if persisted != filteredCount {
		t.Fatalf("persisted rows = %d, want %d", persisted, filteredCount)
	}
}

func TestExerciseModel_FiltersExactPromptRowAndSkipsWarmup(t *testing.T) {
	store := testutil.TempStore(t)
	runner := &stubExerciseRunner{}
	cfg := &core.Config{
		Providers: map[string]core.ProviderConfig{
			"ollama": {IsLocal: true},
		},
	}

	handler := ExerciseModel(runner, store, cfg, "ExerciseBot")
	req := httptest.NewRequest(http.MethodPost, "/api/models/exercise", strings.NewReader(`{"model":"ollama/test-model","prompt_row":"TOOL_USE:C2","warmup_mode":"skip"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got, want := len(runner.inputs), 1; got != want {
		t.Fatalf("pipeline calls = %d, want %d", got, want)
	}
	wantPrompt := "Query the agent-owned database table bench_sessions using query_table and report how many rows have created_today = 1."
	if runner.inputs[0].Content != wantPrompt {
		t.Fatalf("prompt = %q, want %q", runner.inputs[0].Content, wantPrompt)
	}
	body := jsonBody(t, rec)
	if int(body["total"].(float64)) != 1 {
		t.Fatalf("total = %v, want 1", body["total"])
	}
	warmup := body["warmup"].(map[string]any)
	if skipped, _ := warmup["Skipped"].(bool); !skipped {
		t.Fatalf("warmup should be skipped by request")
	}
	var persisted int
	row := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM exercise_results WHERE model = ? AND intent_class = ? AND complexity = ?`, "ollama/test-model", "TOOL_USE", "moderate")
	if err := row.Scan(&persisted); err != nil {
		t.Fatalf("scan exercise_results: %v", err)
	}
	if persisted != 1 {
		t.Fatalf("persisted rows = %d, want 1", persisted)
	}
}

func TestExerciseModel_FailsRunWhenPromptResultPersistenceFails(t *testing.T) {
	stubResourceSamplerForTest(t)
	stubModelStateSamplerForTest(t)
	store := testutil.TempStore(t)
	runner := &stubExerciseRunner{}
	cfg := &core.Config{}
	if _, err := store.ExecContext(context.Background(), `
CREATE TRIGGER fail_exercise_result_insert
BEFORE INSERT ON exercise_results
BEGIN
    SELECT RAISE(ABORT, 'forced exercise result insert failure');
END;
`); err != nil {
		t.Fatalf("create failing trigger: %v", err)
	}

	handler := ExerciseModel(runner, store, cfg, "ExerciseBot")
	req := httptest.NewRequest(http.MethodPost, "/api/models/exercise", strings.NewReader(`{"model":"ollama/test-model","prompt_row":"TOOL_USE:C0","warmup":"skip"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var status, notes string
	if err := store.QueryRowContext(context.Background(), `SELECT status, COALESCE(notes, '') FROM baseline_runs ORDER BY started_at DESC LIMIT 1`).Scan(&status, &notes); err != nil {
		t.Fatalf("query baseline run: %v", err)
	}
	if status != "failed" {
		t.Fatalf("baseline run status = %q, want failed", status)
	}
	if !strings.Contains(notes, "forced exercise result insert failure") {
		t.Fatalf("baseline run notes = %q, want insert failure detail", notes)
	}
}

func TestExerciseModel_RejectsUnknownIntent(t *testing.T) {
	store := testutil.TempStore(t)
	runner := &stubExerciseRunner{}
	cfg := &core.Config{}

	handler := ExerciseModel(runner, store, cfg, "ExerciseBot")
	req := httptest.NewRequest(http.MethodPost, "/api/models/exercise", strings.NewReader(`{"model":"ollama/test-model","intent_class":"not_real"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if len(runner.inputs) != 0 {
		t.Fatalf("pipeline calls = %d, want 0", len(runner.inputs))
	}
}

// RunModelExercise serves the dashboard's control channel, which acts AS the operator: it must run
// the preset its caller passes, so a control-surface exercise is not quietly run at the HTTP API's
// authority.
func TestRunModelExercise_RunsTheCallersPreset(t *testing.T) {
	stubResourceSamplerForTest(t)
	stubModelStateSamplerForTest(t)
	store := testutil.TempStore(t)
	runner := &stubExerciseRunner{}
	cfg := &core.Config{Providers: map[string]core.ProviderConfig{"ollama": {IsLocal: true}}}

	if _, err := RunModelExercise(context.Background(), runner, pipeline.PresetBenchmarkControlSurface(), store, cfg, "ExerciseBot", "ollama/test-model", nil, nil); err != nil {
		t.Fatalf("RunModelExercise: %v", err)
	}
	if len(runner.cfgs) == 0 {
		t.Fatal("no pipeline calls")
	}
	for _, c := range runner.cfgs {
		if c.AuthorityMode != pipeline.AuthorityControlSurface {
			t.Fatalf("control-channel exercise ran authority mode %v, want AuthorityControlSurface", c.AuthorityMode)
		}
	}
}
