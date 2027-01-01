package turndiag

import (
	"encoding/json"
	"roboticus/internal/llm"
	"sync"
	"time"

	"roboticus/internal/db"
)

type TurnDiagnosticSummary struct {
	TurnID            string `json:"turn_id"`
	SessionID         string `json:"session_id"`
	Channel           string `json:"channel"`
	Status            string `json:"status"`
	FinalModel        string `json:"final_model,omitempty"`
	FinalProvider     string `json:"final_provider,omitempty"`
	TotalMs           int64  `json:"total_ms"`
	InferenceAttempts int    `json:"inference_attempts"`
	TotalInferenceMs  int64  `json:"total_inference_ms"`
	MaxAttemptMs      int64  `json:"max_attempt_ms"`
	// ToolMs, FrameworkStageMs and ResidualMs reconcile TotalMs (KOP-209): TotalInferenceMs +
	// ToolMs + FrameworkStageMs + ResidualMs == TotalMs. ResidualMs is time no event measured and
	// is signed. See turn_diagnostics_reconcile.go.
	ToolMs            int64 `json:"tool_ms"`
	FrameworkStageMs  int64 `json:"framework_stage_ms"`
	ResidualMs        int64 `json:"residual_ms"`
	PromptTokensTotal int   `json:"prompt_tokens_total"`
	DecodeTokensTotal int   `json:"decode_tokens_total"`
	// FirstAttemptPromptTokens is the provider-reported prompt size of the first
	// model attempt. It is the measured value that RequestAssembledTokens estimates.
	FirstAttemptPromptTokens int    `json:"first_attempt_prompt_tokens,omitempty"`
	FallbackCount            int    `json:"fallback_count"`
	ToolCallCount            int    `json:"tool_call_count"`
	GuardRetryCount          int    `json:"guard_retry_count"`
	ReplaySuppressionCount   int    `json:"replay_suppression_count"`
	RequestMessages          int    `json:"request_messages"`
	RequestMessagesJSON      string `json:"request_messages_json,omitempty"`
	RequestTools             int    `json:"request_tools"`
	RequestApproxTokens      int    `json:"request_approx_tokens"`
	// RequestToolSchemaTokens and RequestAssembledTokens split the request estimate so an overflow
	// dominated by the tool preamble is distinguishable from one dominated by the conversation.
	RequestToolSchemaTokens int `json:"request_tool_schema_tokens"`
	RequestAssembledTokens  int `json:"request_assembled_tokens"`
	// RequestToolSchemasJSON is the bounded capture of the tool schemas actually offered. The token
	// figures above are ESTIMATES from EstimateTokens; this is the payload they were estimated from,
	// so an overflow blamed on the estimator under-counting dense JSON can be settled from bytes.
	RequestToolSchemasJSON string `json:"request_tool_schemas_json,omitempty"`
	// ProviderRateLimitJSON is the worst provider rate-limit observation seen across every
	// provider call this turn made: remaining request/token headroom, any Retry-After, and
	// whether the provider explicitly signalled throttling. Empty means the provider
	// published nothing, which is UNKNOWN and must not be read as healthy.
	//
	// It exists so a cloud failure can be attributed to throttling rather than guessed at.
	// Without it every provider failure collapsed into an unfalsifiable "provider
	// degraded", which deferred the Kimi baselining for several releases on a cause the
	// evidence later contradicted (KOP-191 (#439)).
	ProviderRateLimitJSON string  `json:"provider_rate_limit_json,omitempty"`
	ContextPressure       string  `json:"context_pressure,omitempty"`
	ResourcePressure      string  `json:"resource_pressure,omitempty"`
	ResourceSnapshotJSON  string  `json:"resource_snapshot_json,omitempty"`
	PrimaryDiagnosis      string  `json:"primary_diagnosis,omitempty"`
	DiagnosisConfidence   float64 `json:"diagnosis_confidence,omitempty"`
	UserNarrative         string  `json:"user_narrative,omitempty"`
	OperatorNarrative     string  `json:"operator_narrative,omitempty"`
	RecommendationsJSON   string  `json:"recommendations_json,omitempty"`
}

type TurnDiagnosticEvent struct {
	EventID         string         `json:"event_id"`
	TurnID          string         `json:"turn_id"`
	Seq             int            `json:"seq"`
	Type            string         `json:"type"`
	AtMs            int64          `json:"at_ms"`
	DurationMs      int64          `json:"duration_ms,omitempty"`
	ParentEventID   string         `json:"parent_event_id,omitempty"`
	Status          string         `json:"status"`
	OperatorSummary string         `json:"operator_summary,omitempty"`
	UserSummary     string         `json:"user_summary,omitempty"`
	Details         map[string]any `json:"details,omitempty"`
	// timed is true for RecordTimedEvent: DurationMs is the measured cost of the reported work,
	// not the framework gap since the previous event. Reconciliation buckets by it.
	timed bool
}

type TurnRecommendation struct {
	Kind                string   `json:"kind"`
	Subject             string   `json:"subject,omitempty"`
	ReasonCode          string   `json:"reason_code"`
	Confidence          float64  `json:"confidence"`
	EvidenceEventIDs    []string `json:"evidence_event_ids,omitempty"`
	OperatorExplanation string   `json:"operator_explanation,omitempty"`
	UserExplanation     string   `json:"user_explanation,omitempty"`
	ApplyPayloadJSON    string   `json:"apply_payload_json,omitempty"`
}

type TurnDiagnosticsRecorder struct {
	mu sync.Mutex
	// rateLimits is the turn's provider rate-limit collector. It lives on the RECORDER so
	// the observation is folded in at the single diagnostics-flush chokepoint, which every
	// turn reaches on every exit path -- including turns that fail before any post-inference
	// stage runs. Attaching it at a stage instead meant the record existed only for turns
	// that SUCCEEDED, i.e. never for the failures it was built to explain (KOP-191 (#439)).
	rateLimits        *llm.RateLimitCollector
	start             time.Time
	seq               int
	flushedEvents     int
	dirty             bool
	finalized         bool
	activeAttempt     *diagnosticAttemptState
	completedAttempts int
	lastRetryKind     string
	// retryTokenSpend accumulates the input+output tokens of every model attempt
	// that completed AFTER the turn's first answer (i.e. guard/react
	// retries). It is the observable per-turn retry token spend the cost ceiling
	// gates on (Rule 7: token budgets are not advisory). Derived from the
	// model_attempt_finished lifecycle events the recorder already receives as the
	// inference observer — no DB round-trip, no new concurrency.
	retryTokenSpend int
	summary         TurnDiagnosticSummary
	events          []TurnDiagnosticEvent
	recommendations []TurnRecommendation
}

func NewTurnDiagnosticsRecorder(sessionID, turnID, channel string) *TurnDiagnosticsRecorder {
	return &TurnDiagnosticsRecorder{
		start: time.Now(),
		summary: TurnDiagnosticSummary{
			TurnID:    turnID,
			SessionID: sessionID,
			Channel:   channel,
			Status:    StatusRunning,
		},
		dirty: true,
	}
}

func (r *TurnDiagnosticsRecorder) RecordEvent(eventType, status, operatorSummary, userSummary string, details map[string]any) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	id := db.NewID()
	details = r.annotateLifecycleDetails(eventType, details)
	atMs := time.Since(r.start).Milliseconds()
	// While a model inference attempt is active, wall-clock time belongs to that
	// attempt (recorded via model_attempt_finished). Milestones emitted during
	// flight (such as stage_liveness_warning) must not bill in-flight model time
	// to FrameworkStageMs, which otherwise double-counts inference duration.
	gapMs := int64(0)
	if r.activeAttempt == nil {
		gapMs = r.elapsedSincePreviousEvent(atMs)
	}
	r.events = append(r.events, TurnDiagnosticEvent{
		EventID:         id,
		TurnID:          r.summary.TurnID,
		Seq:             r.seq,
		Type:            eventType,
		AtMs:            atMs,
		DurationMs:      gapMs,
		Status:          status,
		OperatorSummary: operatorSummary,
		UserSummary:     userSummary,
		Details:         cloneDiagnosticMap(details),
	})
	r.applyLifecycleEvent(eventType, status, details, time.Now())
	r.dirty = true
	return id
}

// elapsedSincePreviousEvent gives a MILESTONE event the cost of the work that produced it: the time
// since the previous event ENDED. Caller must hold r.mu.
//
// WHY. RecordEvent left DurationMs at zero, so `SELECT event_type, SUM(duration_ms) ... GROUP BY 1`
// -- the obvious way to ask where a turn's non-model time went -- returned nothing for every
// framework stage, and the answer was recoverable only by differencing at_ms across rows. That is a
// trick the reader has to already know, and not knowing it is why an investigation into framework
// spend (2026-08-08) first concluded the data was missing when it was merely unsurfaced. Rule 13
// asks for state you can root-cause FROM, which means the obvious query has to work.
//
// Measured from the PREVIOUS EVENT'S END, not its start: a timed event (model_attempt_finished)
// carries AtMs = attempt start and DurationMs = the model's elapsed, so differencing from its start
// would bill the model's 106s to whatever stage happened to follow it -- the exact misattribution
// being fixed elsewhere in this release.
func (r *TurnDiagnosticsRecorder) elapsedSincePreviousEvent(atMs int64) int64 {
	// The LATEST end, not the last appended event's end: a parallel tool batch records its results
	// in call order, so the last row appended can end before an earlier one. Measuring from it
	// would bill the longer tool's remaining time to this stage (KOP-209).
	prevEndMs := int64(0)
	for _, prev := range r.events {
		if end := prev.AtMs + prev.DurationMs; end > prevEndMs {
			prevEndMs = end
		}
	}
	if atMs <= prevEndMs {
		return 0
	}
	return atMs - prevEndMs
}

func (r *TurnDiagnosticsRecorder) RecordTimedEvent(eventType, status, operatorSummary, userSummary string, started time.Time, parentEventID string, details map[string]any) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	id := db.NewID()
	details = r.annotateLifecycleDetails(eventType, details)
	r.events = append(r.events, TurnDiagnosticEvent{
		EventID:         id,
		TurnID:          r.summary.TurnID,
		Seq:             r.seq,
		Type:            eventType,
		AtMs:            started.Sub(r.start).Milliseconds(),
		DurationMs:      time.Since(started).Milliseconds(),
		ParentEventID:   parentEventID,
		Status:          status,
		OperatorSummary: operatorSummary,
		UserSummary:     userSummary,
		Details:         cloneDiagnosticMap(details),
		timed:           true,
	})
	r.applyLifecycleEvent(eventType, status, details, started)
	r.dirty = true
	return id
}

func (r *TurnDiagnosticsRecorder) SetSummaryField(key string, value any) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch key {
	case "turn_id":
		r.summary.TurnID = diagnosticToString(value)
		for i := range r.events {
			if r.events[i].TurnID == "" {
				r.events[i].TurnID = r.summary.TurnID
			}
		}
	case "session_id":
		r.summary.SessionID = diagnosticToString(value)
	case "channel":
		r.summary.Channel = diagnosticToString(value)
	case "status":
		r.summary.Status = diagnosticToString(value)
	case "final_model":
		r.summary.FinalModel = diagnosticToString(value)
	case "final_provider":
		r.summary.FinalProvider = diagnosticToString(value)
	case "context_pressure":
		r.summary.ContextPressure = diagnosticToString(value)
	case "resource_pressure":
		r.summary.ResourcePressure = diagnosticToString(value)
	case "resource_snapshot", "resource_snapshot_json":
		if raw, ok := value.(string); ok {
			r.summary.ResourceSnapshotJSON = raw
		} else if buf, err := json.Marshal(value); err == nil {
			r.summary.ResourceSnapshotJSON = string(buf)
		}
	case "primary_diagnosis":
		r.summary.PrimaryDiagnosis = diagnosticToString(value)
	case "user_narrative":
		r.summary.UserNarrative = diagnosticToString(value)
	case "operator_narrative":
		r.summary.OperatorNarrative = diagnosticToString(value)
	case "diagnosis_confidence":
		r.summary.DiagnosisConfidence = diagnosticToFloat64(value)
	case "request_messages":
		r.summary.RequestMessages = DiagnosticToInt(value)
	case "request_messages_json":
		r.summary.RequestMessagesJSON = diagnosticToString(value)
	case "request_tools":
		r.summary.RequestTools = DiagnosticToInt(value)
	case "request_approx_tokens":
		r.summary.RequestApproxTokens = DiagnosticToInt(value)
	case "request_tool_schema_tokens":
		r.summary.RequestToolSchemaTokens = DiagnosticToInt(value)
	case "request_assembled_tokens":
		r.summary.RequestAssembledTokens = DiagnosticToInt(value)
	case "request_tool_schemas_json":
		r.summary.RequestToolSchemasJSON = diagnosticToString(value)
	case "provider_rate_limit_json":
		r.summary.ProviderRateLimitJSON = diagnosticToString(value)
	}
	r.dirty = true
}

func (r *TurnDiagnosticsRecorder) IncrementSummaryCounter(key string, delta int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch key {
	case "inference_attempts":
		r.summary.InferenceAttempts += delta
	case "fallback_count":
		r.summary.FallbackCount += delta
	case "tool_call_count":
		r.summary.ToolCallCount += delta
	case "guard_retry_count":
		r.summary.GuardRetryCount += delta
	case "replay_suppression_count":
		r.summary.ReplaySuppressionCount += delta
	}
	r.dirty = true
}

func (r *TurnDiagnosticsRecorder) AddRecommendation(rec TurnRecommendation) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recommendations = append(r.recommendations, rec)
	r.dirty = true
}

func (r *TurnDiagnosticsRecorder) SummarySnapshot() TurnDiagnosticSummary {
	if r == nil {
		return TurnDiagnosticSummary{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.summary
}

func (r *TurnDiagnosticsRecorder) Finish(finalStatus string) (TurnDiagnosticSummary, []TurnDiagnosticEvent) {
	if r == nil {
		return TurnDiagnosticSummary{}, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if finalStatus != "" {
		r.summary.Status = finalStatus
	}
	r.summary.TotalMs = time.Since(r.start).Milliseconds()
	r.applyReconciliation(&r.summary)
	if len(r.recommendations) > 0 {
		if buf, err := json.Marshal(r.recommendations); err == nil {
			r.summary.RecommendationsJSON = string(buf)
		}
	}
	outEvents := make([]TurnDiagnosticEvent, len(r.events))
	for i, ev := range r.events {
		if ev.TurnID == "" {
			ev.TurnID = r.summary.TurnID
		}
		outEvents[i] = ev
	}
	return r.summary, outEvents
}

func (r *TurnDiagnosticsRecorder) SnapshotForFlush(finalStatus string) (TurnDiagnosticSummary, []TurnDiagnosticEvent, bool) {
	if r == nil {
		return TurnDiagnosticSummary{}, nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if finalStatus != "" {
		r.summary.Status = finalStatus
		r.finalized = true
		r.dirty = true
	}
	if !r.dirty && r.flushedEvents >= len(r.events) {
		return TurnDiagnosticSummary{}, nil, false
	}
	summary := r.summary
	summary.TotalMs = time.Since(r.start).Milliseconds()
	// Rule 14: an attempt still ACTIVE at flush time never finished, so the
	// "model_attempt_finished" branch never contributed its duration. That is exactly the
	// attempt that killed the turn -- a call cut off by the local-call timeout, a cancelled
	// context, a crash mid-inference -- and it is the one whose length explains the failure.
	//
	// Without this, such a turn records total_inference_ms=0 beside a total_ms of five minutes,
	// which reads as "the time went somewhere other than the model" and is the opposite of the
	// truth. That reading misdirected two triage passes on long_mixed_topic_continuity before a
	// session-wide comparison established the turn had simply been killed mid-call.
	//
	// Folded into the SNAPSHOT rather than r.summary so a later flush of the same turn, or a
	// finish event arriving afterwards, cannot double-count it.
	if r.activeAttempt != nil {
		inflightMs := time.Since(r.activeAttempt.Started).Milliseconds()
		summary.TotalInferenceMs += inflightMs
		if inflightMs > summary.MaxAttemptMs {
			summary.MaxAttemptMs = inflightMs
		}
	}
	r.applyReconciliation(&summary)
	if len(r.recommendations) > 0 {
		if buf, err := json.Marshal(r.recommendations); err == nil {
			summary.RecommendationsJSON = string(buf)
		}
	}
	derivedStatus := finalTurnStatus(summary, r.events)
	if summary.Status == "" || summary.Status == StatusRunning || summary.Status == StatusOK || (summary.Status == StatusDegraded && derivedStatus == StatusOK) {
		summary.Status = derivedStatus
	}
	newEvents := make([]TurnDiagnosticEvent, len(r.events[r.flushedEvents:]))
	for i, ev := range r.events[r.flushedEvents:] {
		if ev.TurnID == "" {
			ev.TurnID = summary.TurnID
		}
		newEvents[i] = ev
	}
	r.flushedEvents = len(r.events)
	r.dirty = false
	return summary, newEvents, true
}

// coercion + map helpers moved to turn_diagnostics_coerce.go (500-line cap).
// model-call attempt lifecycle moved to turn_diagnostics_lifecycle.go (same cap).
