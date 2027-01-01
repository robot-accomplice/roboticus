package routes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
	hostsampler "roboticus/internal/hostresources/sampler"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
	"roboticus/internal/modelsampler"
	"roboticus/internal/modelstate"
	"roboticus/internal/pipeline"
	"roboticus/internal/statsview"
)

type baselineRunStartRequest struct {
	RunID             string   `json:"run_id,omitempty"`
	Initiator         string   `json:"initiator,omitempty"`
	Models            []string `json:"models"`
	Iterations        int      `json:"iterations,omitempty"`
	ConfigFingerprint string   `json:"config_fingerprint,omitempty"`
	GitRevision       string   `json:"git_revision,omitempty"`
	Notes             string   `json:"notes,omitempty"`
}

type baselineRunResultRequest struct {
	TurnID          string          `json:"turn_id,omitempty"`
	Model           string          `json:"model"`
	IntentClass     string          `json:"intent_class"`
	Complexity      string          `json:"complexity"`
	Prompt          string          `json:"prompt"`
	Content         string          `json:"content,omitempty"`
	Quality         float64         `json:"quality"`
	LatencyMs       int64           `json:"latency_ms"`
	PhaseTimings    json.RawMessage `json:"phase_timings,omitempty"`
	Passed          bool            `json:"passed"`
	ResultClass     string          `json:"result_class,omitempty"`
	ErrorMsg        string          `json:"error_msg,omitempty"`
	ResourceStart   json.RawMessage `json:"resource_start,omitempty"`
	ResourceEnd     json.RawMessage `json:"resource_end,omitempty"`
	ModelStateStart json.RawMessage `json:"model_state_start,omitempty"`
	ModelStateEnd   json.RawMessage `json:"model_state_end,omitempty"`
	// A submitting runner grades its own rows, so it is the only source for why a score came out
	// as it did and whether the tool ledger was readable at all. Dropping them here would leave
	// externally-submitted rows as the one kind that cannot be argued with later.
	GradingReasons []string `json:"grading_reasons,omitempty"`
	LedgerFault    string   `json:"ledger_fault,omitempty"`
}

type baselineRunCompleteRequest struct {
	Status string   `json:"status,omitempty"`
	Notes  string   `json:"notes,omitempty"`
	Models []string `json:"models,omitempty"`
}

type topicNotifier interface {
	NotifyTopicChanged(topic string)
}

func notifyStatsChanged(notifier topicNotifier) {
	if notifier != nil {
		notifier.NotifyTopicChanged("stats")
	}
}

func firstTopicNotifier(notifiers []topicNotifier) topicNotifier {
	if len(notifiers) == 0 {
		return nil
	}
	return notifiers[0]
}

// StartExerciseRun records metadata for a new baseline/exercise run.
func StartExerciseRun(store *db.Store, cfg *core.Config, notifiers ...topicNotifier) http.HandlerFunc {
	notifier := firstTopicNotifier(notifiers)
	return func(w http.ResponseWriter, r *http.Request) {
		var req baselineRunStartRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if len(req.Models) == 0 {
			writeError(w, http.StatusBadRequest, "models are required")
			return
		}
		if req.RunID == "" {
			req.RunID = db.NewID()
		}
		if req.Initiator == "" {
			req.Initiator = "api"
		}
		if req.Iterations < 1 {
			req.Iterations = 1
		}
		if err := db.InsertBaselineRun(r.Context(), store, db.BaselineRunRow{
			RunID:             req.RunID,
			Initiator:         req.Initiator,
			Status:            "running",
			ModelCount:        len(req.Models),
			Models:            req.Models,
			Iterations:        req.Iterations,
			ConfigFingerprint: req.ConfigFingerprint,
			GitRevision:       req.GitRevision,
			Notes:             req.Notes,
			StartResources:    snapshotPtr(hostsampler.Sample(r.Context())),
			StartModelStates:  modelsampler.SampleMany(r.Context(), cfg, req.Models),
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to start exercise run")
			return
		}
		notifyStatsChanged(notifier)
		writeJSON(w, http.StatusOK, map[string]any{"run_id": req.RunID})
	}
}

// AppendExerciseRunResult persists one prompt-level outcome under a baseline run.
func AppendExerciseRunResult(store *db.Store, notifiers ...topicNotifier) http.HandlerFunc {
	notifier := firstTopicNotifier(notifiers)
	return func(w http.ResponseWriter, r *http.Request) {
		runID := chi.URLParam(r, "runID")
		if runID == "" {
			writeError(w, http.StatusBadRequest, "run_id is required")
			return
		}
		var req baselineRunResultRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.Model == "" || req.IntentClass == "" || req.Complexity == "" || req.Prompt == "" {
			writeError(w, http.StatusBadRequest, "model, intent_class, complexity, and prompt are required")
			return
		}
		if err := db.InsertExerciseResult(r.Context(), store, db.ExerciseResultRow{
			ID:              db.NewID(),
			RunID:           runID,
			TurnID:          req.TurnID,
			Model:           req.Model,
			IntentClass:     req.IntentClass,
			Complexity:      req.Complexity,
			Prompt:          req.Prompt,
			Content:         req.Content,
			Quality:         req.Quality,
			LatencyMs:       req.LatencyMs,
			PhaseTimings:    strings.TrimSpace(string(req.PhaseTimings)),
			Passed:          req.Passed,
			ResultClass:     req.ResultClass,
			ErrorMsg:        req.ErrorMsg,
			ResourceStart:   hostresources.FromJSON(string(req.ResourceStart)),
			ResourceEnd:     hostresources.FromJSON(string(req.ResourceEnd)),
			ModelStateStart: modelstate.FromJSON(string(req.ModelStateStart)),
			ModelStateEnd:   modelstate.FromJSON(string(req.ModelStateEnd)),
			GradingReasons:  req.GradingReasons,
			LedgerFault:     req.LedgerFault,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to persist exercise result")
			return
		}
		notifyStatsChanged(notifier)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// CompleteExerciseRun marks a baseline run completed, failed, or canceled.
func CompleteExerciseRun(store *db.Store, cfg *core.Config, notifiers ...topicNotifier) http.HandlerFunc {
	notifier := firstTopicNotifier(notifiers)
	return func(w http.ResponseWriter, r *http.Request) {
		runID := chi.URLParam(r, "runID")
		if runID == "" {
			writeError(w, http.StatusBadRequest, "run_id is required")
			return
		}
		var req baselineRunCompleteRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.Status == "" {
			req.Status = "completed"
		}
		switch req.Status {
		case "completed", "failed", "canceled":
		default:
			writeError(w, http.StatusBadRequest, "status must be completed, failed, or canceled")
			return
		}
		if err := db.CompleteBaselineRun(r.Context(), store, runID, req.Status, req.Notes, snapshotPtr(hostsampler.Sample(r.Context())), modelsampler.SampleMany(r.Context(), cfg, req.Models)); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to finalize exercise run")
			return
		}
		notifyStatsChanged(notifier)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// ListExerciseRuns returns recent baseline/exercise runs.
func ListExerciseRuns(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := 20
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				limit = parsed
			}
		}
		writeJSON(w, http.StatusOK, statsview.ReadExerciseRuns(r.Context(), store, limit))
	}
}

// ExerciseModel runs the exercise matrix against a specific model through the
// same pipeline-owned request path the CLI uses. Baselines must reflect real
// runtime behavior, not a stripped direct-LLM bypass.
func ExerciseModel(p pipeline.Runner, store *db.Store, cfg *core.Config, agentName string, notifiers ...topicNotifier) http.HandlerFunc {
	notifier := firstTopicNotifier(notifiers)
	return func(w http.ResponseWriter, r *http.Request) {
		params, ok := parseExerciseModelRequest(w, r)
		if !ok {
			return
		}
		// The HTTP route runs at the configured API authority: it cannot say who is calling.
		summary, err := runModelExerciseCore(r.Context(), p, pipeline.PresetBenchmark(), store, cfg, agentName, params, notifier, nil)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				status = http.StatusRequestTimeout
			}
			writeError(w, status, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, summary)
	}
}

// runModelExerciseCore runs the exercise matrix for one model through the pipeline
// (the same path the CLI uses), records the baseline-run lifecycle + per-prompt
// results, and returns the summary. Shared by the HTTP ExerciseModel route and the
// dashboard's async run-exercise control so both go through one tested path.
func runModelExerciseCore(ctx context.Context, p pipeline.Runner, preset pipeline.Config, store *db.Store, cfg *core.Config, agentName string, params exerciseModelParams, notifier topicNotifier, onProgress func(done, total int)) (map[string]any, error) {
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{
		RunID:            params.RunID,
		Initiator:        "api",
		Status:           "running",
		ModelCount:       1,
		Models:           []string{params.Model},
		Iterations:       params.Iterations,
		Notes:            params.Notes,
		StartResources:   snapshotPtr(hostsampler.Sample(ctx)),
		StartModelStates: modelsampler.SampleMany(ctx, cfg, []string{params.Model}),
	}); err != nil {
		return nil, fmt.Errorf("failed to start exercise run: %w", err)
	}
	notifyStatsChanged(notifier)
	runStatus := "completed"
	runNotes := ""
	defer func() {
		status := runStatus
		notes := runNotes
		if ctx.Err() != nil {
			status = "canceled"
			notes = ctx.Err().Error()
		}
		if err := db.CompleteBaselineRun(context.Background(), store, params.RunID, status, notes, snapshotPtr(hostsampler.Sample(context.Background())), modelsampler.SampleMany(context.Background(), cfg, []string{params.Model})); err != nil {
			log.Warn().Err(err).Str("run_id", params.RunID).Msg("exercise: failed to finalize exercise run")
		} else {
			notifyStatsChanged(notifier)
		}
	}()

	collector := newExerciseResultCollector(store, params, notifier)

	// Live progress: the header carries the matrix size; each completed prompt
	// advances the bar. onProgress is nil for callers that don't render progress.
	var promptsTotal, promptsDone int
	report, err := llm.ExerciseModels(ctx, llm.ExerciseRequest{
		Models:       []string{params.Model},
		IntentFilter: params.IntentFilter,
		PromptFilter: params.PromptRow,
		Iterations:   params.Iterations,
		SendPrompt:   modelbench.PipelinePromptSender(p, store, agentName, preset, nil),
		SendWarmup:   modelbench.PipelineWarmupSender(p, store, agentName, preset, nil),
		OnPromptHeader: func(total int) {
			promptsTotal = total
			if onProgress != nil {
				onProgress(0, total)
			}
		},
		OnPrompt: func(o llm.PromptOutcome) {
			collector.onPrompt(o)
			promptsDone++
			if onProgress != nil {
				onProgress(promptsDone, promptsTotal)
			}
		},
		SampleModelState: func(ctx context.Context, model string) *modelstate.Snapshot {
			snapshot := modelsampler.Sample(ctx, cfg, model)
			if snapshot.Empty() {
				return nil
			}
			return &snapshot
		},
		WarmupMode:   params.WarmupMode,
		IsLocal:      func(model string) bool { return llm.ExerciseModelIsLocal(cfg, model) },
		ModelTimeout: func(model string) time.Duration { return llm.ExerciseModelTimeout(cfg, model) },
	})
	if err != nil {
		return nil, err
	}
	collector.Flush() // persist any rows still buffered (batched); may set collector.Err
	if collector.Err != nil {
		runStatus = "failed"
		runNotes = collector.Err.Error()
		return nil, fmt.Errorf("failed to persist exercise result: %w", collector.Err)
	}
	modelResult := report.Models[0]

	return map[string]any{
		"model":          params.Model,
		"run_id":         params.RunID,
		"iterations":     params.Iterations,
		"intent_class":   params.IntentClass,
		"prompt_row":     params.PromptRow,
		"warmup_mode":    string(params.WarmupMode),
		"total":          len(collector.Results),
		"pass":           modelResult.Pass,
		"fail":           modelResult.Fail,
		"avg_quality":    modelResult.AvgQuality,
		"intent_quality": modelResult.IntentQuality,
		"warmup":         modelResult.Warmup,
		"results":        collector.Results,
	}, nil
}

// RunModelExercise runs a default full-matrix exercise for one model through the
// pipeline. Exported for the dashboard's async run-exercise control, which calls it
// in a background goroutine. The change is recorded as a baseline run; results feed
// the comparison scorecard.
// RunModelExercise exercises one model through the real pipeline. onProgress, if
// non-nil, is called with (promptsDone, promptsTotal) as the matrix advances, so a
// caller can render a live per-model progress bar. preset carries the starting surface's
// authority (see pipeline.PresetBenchmarkControlSurface).
func RunModelExercise(ctx context.Context, p pipeline.Runner, preset pipeline.Config, store *db.Store, cfg *core.Config, agentName, model string, notifier topicNotifier, onProgress func(done, total int)) (map[string]any, error) {
	return runModelExerciseCore(ctx, p, preset, store, cfg, agentName, exerciseModelParams{
		Model:      model,
		RunID:      db.NewID(),
		Iterations: 1,
		WarmupMode: llm.ExerciseWarmupAuto,
	}, notifier, onProgress)
}

// GetExerciseStatus returns which models have usable exercise evidence and how
// many intent slices are represented. Raw placeholder rows are intentionally not
// baseline evidence for --new-only selection.
func GetExerciseStatus(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		counts := db.ExerciseEvidenceCountByModel(r.Context(), store)
		writeJSON(w, http.StatusOK, map[string]any{
			"models": counts,
		})
	}
}

// GetExerciseScorecard returns per-model per-intent quality averages from
// the latest exercise run for each model. The frontend uses this to render a
// quality matrix in the Model Scorecard card.
func GetExerciseScorecard(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, statsview.ReadExerciseScorecard(r.Context(), store))
	}
}
