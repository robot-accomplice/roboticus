package pipeline

import "time"

// Model-call attempt lifecycle for the turn diagnostics recorder: what the turn is
// currently waiting on, why a given model call was made, and what each finished
// attempt contributes to the turn's aggregates. Split out of turn_diagnostics.go,
// which owns event recording and summary assembly, under the 500-line cap.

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
		// repair-purpose attempt (guard repair or provider fallback) is a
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
		r.addAttemptMs(details, started)
		r.summary.PromptTokensTotal += diagnosticToInt(details["tokens_in"])
		if r.summary.FirstAttemptPromptTokens == 0 {
			r.summary.FirstAttemptPromptTokens = diagnosticToInt(details["tokens_in"])
		}
		r.summary.DecodeTokensTotal += diagnosticToInt(details["tokens_out"])
		if status == diagStatusOK {
			r.lastRetryKind = ""
		}
	case "model_attempt_abandoned":
		// The caller cancelled, but the provider was working until then: that time is inference.
		// The attempt is also over, so it must stop being ACTIVE, or every later snapshot adds
		// in-flight time for a call that ended (KOP-209). Not a completed answer, so
		// completedAttempts and the token totals are unchanged.
		r.activeAttempt = nil
		r.addAttemptMs(details, started)
	case "guard_retry_scheduled":
		r.lastRetryKind = "guard"
	case "fallback_triggered":
		r.lastRetryKind = "provider_fallback"
	case "response_finalized":
		r.lastRetryKind = ""
	}
}

func (r *TurnDiagnosticsRecorder) addAttemptMs(details map[string]any, started time.Time) {
	attemptMs := int64(diagnosticToInt(details["latency_ms"]))
	if attemptMs == 0 && !started.IsZero() {
		// The event is TIMED, so its duration is known even when the payload omits it. Relying
		// on the details field alone is what let a failed attempt count as zero inference: the
		// failure path recorded `elapsed_ms` while this reads `latency_ms`, so the model's own
		// failed time was billed to the framework (total minus inference). That is fixed at the
		// emitter, and this fallback means the next emitter that forgets the field cannot
		// reopen it -- the measured elapsed is the source of truth, the field is an optimisation.
		attemptMs = time.Since(started).Milliseconds()
	}
	r.summary.TotalInferenceMs += attemptMs
	if attemptMs > r.summary.MaxAttemptMs {
		r.summary.MaxAttemptMs = attemptMs
	}
}
