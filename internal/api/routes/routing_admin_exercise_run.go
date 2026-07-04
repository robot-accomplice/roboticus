package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/modelbench"
)

// exerciseModelParams holds the validated inputs for a single-model exercise run.
type exerciseModelParams struct {
	Model        string
	RunID        string
	Iterations   int
	IntentClass  string
	PromptRow    string
	WarmupMode   llm.ExerciseWarmupMode
	IntentFilter *llm.IntentClass
	Notes        string
}

// parseExerciseModelRequest decodes and validates the exercise request body.
// On any validation failure it writes the error response and returns ok=false.
func parseExerciseModelRequest(w http.ResponseWriter, r *http.Request) (exerciseModelParams, bool) {
	var req struct {
		Model       string `json:"model"`
		RunID       string `json:"run_id,omitempty"`
		Iterations  int    `json:"iterations,omitempty"`
		IntentClass string `json:"intent_class,omitempty"`
		PromptRow   string `json:"prompt_row,omitempty"`
		WarmupMode  string `json:"warmup_mode,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return exerciseModelParams{}, false
	}
	if req.Model == "" {
		writeError(w, http.StatusBadRequest, "model is required")
		return exerciseModelParams{}, false
	}
	p := exerciseModelParams{
		Model:      req.Model,
		RunID:      req.RunID,
		Iterations: req.Iterations,
	}
	if p.RunID == "" {
		p.RunID = db.NewID()
	}
	if p.Iterations < 1 {
		p.Iterations = 1
	}
	p.PromptRow = strings.ToUpper(strings.TrimSpace(req.PromptRow))

	p.WarmupMode = llm.ExerciseWarmupMode(strings.ToLower(strings.TrimSpace(req.WarmupMode)))
	if p.WarmupMode == "" {
		p.WarmupMode = llm.ExerciseWarmupAuto
	}
	if p.WarmupMode != llm.ExerciseWarmupAuto && p.WarmupMode != llm.ExerciseWarmupSkip && p.WarmupMode != llm.ExerciseWarmupForce {
		writeError(w, http.StatusBadRequest, "invalid warmup_mode (want auto, skip, or force)")
		return exerciseModelParams{}, false
	}

	if strings.TrimSpace(req.IntentClass) != "" {
		intent, err := llm.ParseIntentClassStrict(req.IntentClass)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return exerciseModelParams{}, false
		}
		p.IntentFilter = &intent
		p.IntentClass = intent.String()
	}
	if p.PromptRow != "" {
		rowIntent, _, err := llm.ParseExerciseRowSelector(p.PromptRow)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return exerciseModelParams{}, false
		}
		if p.IntentFilter != nil && rowIntent != *p.IntentFilter {
			writeError(w, http.StatusBadRequest, "prompt_row conflicts with intent_class")
			return exerciseModelParams{}, false
		}
	}

	p.Notes = exerciseRunNotes(p)
	return p, true
}

// exerciseRunNotes assembles the human-readable notes describing the active
// intent, prompt, and warmup filters for the run.
func exerciseRunNotes(p exerciseModelParams) string {
	notes := ""
	if p.IntentClass != "" {
		notes = "intent filter: " + p.IntentClass
	}
	if p.PromptRow != "" {
		notes = strings.TrimSpace(notes + " prompt filter: " + p.PromptRow)
	}
	if p.WarmupMode != llm.ExerciseWarmupAuto {
		notes = strings.TrimSpace(notes + " warmup: " + string(p.WarmupMode))
	}
	return notes
}

// promptResult is the wire shape for one prompt-level exercise outcome.
type promptResult struct {
	Intent       string                    `json:"intent"`
	Complexity   string                    `json:"complexity"`
	Prompt       string                    `json:"prompt"`
	Content      string                    `json:"content,omitempty"`
	Quality      float64                   `json:"quality"`
	LatencyMs    int64                     `json:"latency_ms"`
	TurnID       string                    `json:"turn_id,omitempty"`
	PhaseTimings *llm.ExercisePhaseTimings `json:"phase_timings,omitempty"`
	Passed       bool                      `json:"passed"`
	ResultClass  string                    `json:"result_class,omitempty"`
	Error        string                    `json:"error,omitempty"`
}

// exerciseResultCollector accumulates prompt outcomes and persists each one
// under the run. It mirrors the prior inline onPrompt closure: persistence stops
// after the first error, recorded in Err.
type exerciseResultCollector struct {
	store     *db.Store
	runID     string
	model     string
	notifier  topicNotifier
	Results   []promptResult
	resultBuf []db.ExerciseResultRow // scored rows buffered for batched persistence (one collector = one model = serial onPrompt, so no mutex)
	Err       error
}

// apiExerciseResultBatchSize is how many scored rows the dashboard exercise route buffers
// before one write transaction -- keeps the SQLite writer lock held briefly + infrequently
// (the writer-lock-contention discipline), matching the CLI exercise path.
const apiExerciseResultBatchSize = 16

// newExerciseResultCollector sizes the result buffer from the active filters.
func newExerciseResultCollector(store *db.Store, p exerciseModelParams, notifier topicNotifier) *exerciseResultCollector {
	promptCapacity := len(llm.ExerciseMatrix)
	if p.IntentFilter != nil {
		promptCapacity = 0
		for _, prompt := range llm.ExerciseMatrix {
			if prompt.Intent == *p.IntentFilter {
				promptCapacity++
			}
		}
	}
	if p.PromptRow != "" {
		promptCapacity = 1
	}
	return &exerciseResultCollector{
		store:    store,
		runID:    p.RunID,
		model:    p.Model,
		notifier: notifier,
		Results:  make([]promptResult, 0, promptCapacity*p.Iterations),
	}
}

// onPrompt records and persists a single prompt outcome.
func (c *exerciseResultCollector) onPrompt(o llm.PromptOutcome) {
	pr := promptResult{
		Intent:       o.Prompt.Intent.String(),
		Complexity:   o.Prompt.Complexity.String(),
		Prompt:       o.Prompt.Prompt,
		Content:      o.Content,
		Quality:      o.Quality,
		LatencyMs:    o.LatencyMs,
		TurnID:       o.TurnID,
		PhaseTimings: o.PhaseTimings,
		Passed:       o.Passed,
		ResultClass:  string(o.OutcomeClass),
	}
	if o.Err != nil {
		pr.Error = o.Err.Error()
	}
	c.Results = append(c.Results, pr)
	if c.store == nil {
		return
	}
	if c.Err != nil {
		return
	}
	errMsg := ""
	if o.Err != nil {
		errMsg = o.Err.Error()
	}
	c.resultBuf = append(c.resultBuf, db.ExerciseResultRow{
		ID:              db.NewID(),
		RunID:           c.runID,
		TurnID:          o.TurnID,
		Model:           c.model,
		IntentClass:     o.Prompt.Intent.String(),
		Complexity:      o.Prompt.Complexity.String(),
		Prompt:          o.Prompt.Prompt,
		Content:         o.Content,
		Quality:         o.Quality,
		LatencyMs:       o.LatencyMs,
		PhaseTimings:    modelbench.MarshalExercisePhaseTimings(o.PhaseTimings),
		Passed:          o.Passed,
		ResultClass:     string(o.OutcomeClass),
		ErrorMsg:        errMsg,
		ResourceStart:   o.ResourceStart,
		ResourceEnd:     o.ResourceEnd,
		ModelStateStart: o.ModelStateStart,
		ModelStateEnd:   o.ModelStateEnd,
	})
	if len(c.resultBuf) >= apiExerciseResultBatchSize {
		c.Flush()
	}
}

// Flush persists the buffered exercise rows in ONE transaction (batched to keep the SQLite
// writer lock held briefly and INFREQUENTLY -- the writer-lock-contention discipline). Sets
// Err on failure; a no-op on an empty buffer. Called per chunk during the run (from
// onPrompt) and once at completion for the tail; notifies stats-changed only when rows
// actually persist.
func (c *exerciseResultCollector) Flush() {
	if c.store == nil || c.Err != nil || len(c.resultBuf) == 0 {
		return
	}
	if err := db.InsertExerciseResults(context.Background(), c.store, c.resultBuf); err != nil {
		c.Err = err
		return
	}
	c.resultBuf = c.resultBuf[:0]
	notifyStatsChanged(c.notifier)
}
