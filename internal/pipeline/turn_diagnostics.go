package pipeline

import (
	"encoding/json"
	"roboticus/internal/llm"
	"sync"
	"time"

	"roboticus/internal/db"
)

type TurnDiagnosticSummary struct {
	TurnID                 string `json:"turn_id"`
	SessionID              string `json:"session_id"`
	Channel                string `json:"channel"`
	Status                 string `json:"status"`
	FinalModel             string `json:"final_model,omitempty"`
	FinalProvider          string `json:"final_provider,omitempty"`
	TotalMs                int64  `json:"total_ms"`
	InferenceAttempts      int    `json:"inference_attempts"`
	TotalInferenceMs       int64  `json:"total_inference_ms"`
	MaxAttemptMs           int64  `json:"max_attempt_ms"`
	PromptTokensTotal      int    `json:"prompt_tokens_total"`
	DecodeTokensTotal      int    `json:"decode_tokens_total"`
	FallbackCount          int    `json:"fallback_count"`
	ToolCallCount          int    `json:"tool_call_count"`
	GuardRetryCount        int    `json:"guard_retry_count"`
	VerifierRetryCount     int    `json:"verifier_retry_count"`
	ReplaySuppressionCount int    `json:"replay_suppression_count"`
	RequestMessages        int    `json:"request_messages"`
	RequestMessagesJSON    string `json:"request_messages_json,omitempty"`
	RequestTools           int    `json:"request_tools"`
	RequestApproxTokens    int    `json:"request_approx_tokens"`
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
	// evidence later contradicted (#439).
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
	// that SUCCEEDED, i.e. never for the failures it was built to explain (#439).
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
	// that completed AFTER the turn's first answer (i.e. guard/verifier/react
	// retries). It is the observable per-turn retry token spend the cost ceiling
	// gates on (Rule 7: token budgets are not advisory). Derived from the
	// model_attempt_finished lifecycle events the recorder already receives as the
	// inference observer — no DB round-trip, no new concurrency.
	retryTokenSpend int
	summary         TurnDiagnosticSummary
	events          []TurnDiagnosticEvent
	recommendations []TurnRecommendation
}

type diagnosticAttemptState struct {
	Provider string
	Model    string
	Purpose  string
	Started  time.Time
}

type LivenessSnapshot struct {
	Scope    string
	Phase    string
	Message  string
	Details  map[string]any
	Severity string
}

func NewTurnDiagnosticsRecorder(sessionID, turnID, channel string) *TurnDiagnosticsRecorder {
	return &TurnDiagnosticsRecorder{
		start: time.Now(),
		summary: TurnDiagnosticSummary{
			TurnID:    turnID,
			SessionID: sessionID,
			Channel:   channel,
			Status:    diagStatusRunning,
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
	r.events = append(r.events, TurnDiagnosticEvent{
		EventID:         id,
		TurnID:          r.summary.TurnID,
		Seq:             r.seq,
		Type:            eventType,
		AtMs:            time.Since(r.start).Milliseconds(),
		Status:          status,
		OperatorSummary: operatorSummary,
		UserSummary:     userSummary,
		Details:         cloneDiagnosticMap(details),
	})
	r.applyLifecycleEvent(eventType, status, details, time.Now())
	r.dirty = true
	return id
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
		r.summary.RequestMessages = diagnosticToInt(value)
	case "request_messages_json":
		r.summary.RequestMessagesJSON = diagnosticToString(value)
	case "request_tools":
		r.summary.RequestTools = diagnosticToInt(value)
	case "request_approx_tokens":
		r.summary.RequestApproxTokens = diagnosticToInt(value)
	case "request_tool_schema_tokens":
		r.summary.RequestToolSchemaTokens = diagnosticToInt(value)
	case "request_assembled_tokens":
		r.summary.RequestAssembledTokens = diagnosticToInt(value)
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
	case "verifier_retry_count":
		r.summary.VerifierRetryCount += delta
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
	if len(r.recommendations) > 0 {
		if buf, err := json.Marshal(r.recommendations); err == nil {
			summary.RecommendationsJSON = string(buf)
		}
	}
	derivedStatus := finalTurnStatus(summary, r.events)
	if summary.Status == "" || summary.Status == diagStatusRunning || summary.Status == diagStatusOK || (summary.Status == diagStatusDegraded && derivedStatus == diagStatusOK) {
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

func (r *TurnDiagnosticsRecorder) LivenessSnapshot(stage string, runningFor time.Duration) LivenessSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()

	snap := LivenessSnapshot{
		Scope:    "stage",
		Phase:    "orchestration_wait",
		Message:  "pipeline stage exceeded the liveness threshold",
		Severity: "error",
		Details: map[string]any{
			"stage":          stage,
			"running_for_ms": runningFor.Milliseconds(),
		},
	}

	if r.activeAttempt != nil {
		modelCallRunningFor := time.Since(r.activeAttempt.Started)
		snap.Scope = "model_attempt"
		snap.Details["running_for_ms"] = modelCallRunningFor.Milliseconds()
		snap.Details["provider"] = r.activeAttempt.Provider
		snap.Details["model"] = r.activeAttempt.Model
		snap.Details["model_call_purpose"] = r.activeAttempt.Purpose
		snap.Details["model_call_running_for_ms"] = modelCallRunningFor.Milliseconds()
		if r.completedAttempts == 0 {
			snap.Phase = "initial_model_call_wait"
			snap.Message = "waiting on the first model call to return"
		} else if r.lastRetryKind != "" {
			snap.Phase = "retry_model_call_wait"
			snap.Message = "waiting on the current retry model call after an earlier model call completed"
			snap.Details["retry_kind"] = r.lastRetryKind
		} else {
			snap.Phase = "multi_step_model_call_wait"
			snap.Message = "waiting on a later model call in the same turn"
		}
		return snap
	}

	if r.completedAttempts > 0 {
		snap.Scope = "post_attempt_recovery"
		snap.Phase = "verification_or_guard_recovery"
		snap.Message = "the turn is still running after at least one model response"
		if r.lastRetryKind != "" {
			snap.Details["retry_kind"] = r.lastRetryKind
		}
		return snap
	}

	snap.Phase = "pre_attempt_orchestration"
	snap.Message = "the inference stage is stalled before any model attempt completed"
	return snap
}

func (r *TurnDiagnosticsRecorder) annotateLifecycleDetails(eventType string, details map[string]any) map[string]any {
	if eventType != "model_attempt_started" {
		return details
	}
	if _, ok := details["attempt_purpose"]; ok {
		return details
	}
	if _, ok := details["model_call_purpose"]; ok {
		return details
	}
	out := cloneDiagnosticMap(details)
	if out == nil {
		out = make(map[string]any)
	}
	out["model_call_purpose"] = r.nextModelCallPurpose()
	return out
}

func (r *TurnDiagnosticsRecorder) nextModelCallPurpose() string {
	switch r.lastRetryKind {
	case "guard":
		return "guard_repair"
	case "verifier":
		return "verifier_repair"
	case "provider_fallback":
		return "provider_fallback"
	}
	if r.completedAttempts == 0 {
		return "initial_answer"
	}
	return "multi_step_followup"
}

func (r *TurnDiagnosticsRecorder) applyLifecycleEvent(eventType, status string, details map[string]any, started time.Time) {
	switch eventType {
	case "model_attempt_started":
		r.activeAttempt = &diagnosticAttemptState{
			Provider: diagnosticMapString(details, "provider"),
			Model:    diagnosticMapString(details, "model"),
			Purpose:  diagnosticMapString(details, "model_call_purpose"),
			Started:  started,
		}
	case "model_attempt_finished":
		// Accumulate retry token spend BEFORE clearing the active attempt: a
		// repair-purpose attempt (guard/verifier repair or provider fallback) is a
		// retry-cycle paid call, so its tokens count against the per-turn ceiling.
		// initial_answer and multi_step_followup attempts are NOT retries and are
		// excluded. The active attempt carries the purpose captured at start.
		if r.activeAttempt != nil && modelCallPurposeIsRetry(r.activeAttempt.Purpose) {
			r.retryTokenSpend += diagnosticToInt(details["tokens_in"]) + diagnosticToInt(details["tokens_out"])
		}
		if r.activeAttempt != nil {
			r.activeAttempt = nil
		}
		r.completedAttempts++
		// Rule-14: aggregate per-inference timing so a latency RCA is answerable
		// from turn-level recorded state. Every finished attempt (ok or error) that
		// re-prefills an uncached prompt shows up here as another high-latency,
		// high-prompt-token slice — the KV-cache-miss fingerprint.
		attemptMs := int64(diagnosticToInt(details["latency_ms"]))
		r.summary.TotalInferenceMs += attemptMs
		if attemptMs > r.summary.MaxAttemptMs {
			r.summary.MaxAttemptMs = attemptMs
		}
		r.summary.PromptTokensTotal += diagnosticToInt(details["tokens_in"])
		r.summary.DecodeTokensTotal += diagnosticToInt(details["tokens_out"])
		if status == diagStatusOK {
			r.lastRetryKind = ""
		}
	case "guard_retry_scheduled":
		r.lastRetryKind = "guard"
	case "verifier_retry_scheduled":
		r.lastRetryKind = "verifier"
	case "fallback_triggered":
		r.lastRetryKind = "provider_fallback"
	case "response_finalized":
		r.lastRetryKind = ""
	}
}

// coercion + map helpers moved to turn_diagnostics_coerce.go (500-line cap).
