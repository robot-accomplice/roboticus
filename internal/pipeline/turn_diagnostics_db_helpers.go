// Code organization: part of package pipeline, split from turn_diagnostics_db.go (~500-line cap).
package pipeline

import (
	"fmt"
	"strings"
)

type diagnosticAttemptInfo struct {
	Route  string
	Status string
}

func diagnosticAttemptsFromEvents(events []TurnDiagnosticEvent) []diagnosticAttemptInfo {
	starts := make([]TurnDiagnosticEvent, 0)
	finishes := make([]TurnDiagnosticEvent, 0)
	for _, ev := range events {
		switch ev.Type {
		case "model_attempt_started":
			starts = append(starts, ev)
		case "model_attempt_finished":
			finishes = append(finishes, ev)
		}
	}
	attempts := make([]diagnosticAttemptInfo, 0, len(starts))
	for i, start := range starts {
		finish := TurnDiagnosticEvent{}
		hasFinish := i < len(finishes)
		if hasFinish {
			finish = finishes[i]
		}
		route := diagnosticRouteFromEvent(start)
		if route == "unknown" && hasFinish {
			route = diagnosticRouteFromEvent(finish)
		}
		status := strings.ToLower(strings.TrimSpace(start.Status))
		if hasFinish && strings.TrimSpace(finish.Status) != "" {
			status = strings.ToLower(strings.TrimSpace(finish.Status))
		}
		if status == "" {
			status = "unknown"
		}
		attempts = append(attempts, diagnosticAttemptInfo{Route: route, Status: status})
	}
	return attempts
}

func diagnosticDistinctRoutes(attempts []diagnosticAttemptInfo) int {
	seen := map[string]struct{}{}
	for _, attempt := range attempts {
		route := strings.TrimSpace(attempt.Route)
		if route == "" || route == "unknown" {
			continue
		}
		seen[route] = struct{}{}
	}
	return len(seen)
}

func latestDiagnosticEvent(events []TurnDiagnosticEvent, eventType string) *TurnDiagnosticEvent {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == eventType {
			ev := events[i]
			return &ev
		}
	}
	return nil
}

func diagnosticRouteFromEvent(ev TurnDiagnosticEvent) string {
	provider := diagnosticDetailString(&ev, "provider")
	model := diagnosticDetailString(&ev, "model")
	switch {
	case provider != "" && model != "":
		return provider + "/" + model
	case model != "":
		return model
	case provider != "":
		return provider
	default:
		return "unknown"
	}
}

func diagnosticFinalRoute(summary TurnDiagnosticSummary, attempts []diagnosticAttemptInfo) string {
	switch {
	case strings.TrimSpace(summary.FinalProvider) != "" && strings.TrimSpace(summary.FinalModel) != "":
		return summary.FinalProvider + "/" + summary.FinalModel
	case strings.TrimSpace(summary.FinalModel) != "":
		return summary.FinalModel
	case strings.TrimSpace(summary.FinalProvider) != "":
		return summary.FinalProvider
	case len(attempts) > 0 && strings.TrimSpace(attempts[len(attempts)-1].Route) != "":
		return attempts[len(attempts)-1].Route
	default:
		return "the selected route"
	}
}

func firstViolationName(guardRetry *TurnDiagnosticEvent, responseFinalized *TurnDiagnosticEvent) string {
	if guardRetry != nil {
		if name := firstStringFromAny(guardRetry.Details["violations"]); name != "" {
			return name
		}
	}
	if responseFinalized != nil {
		if name := firstStringFromAny(responseFinalized.Details["guard_violations"]); name != "" {
			return name
		}
	}
	return ""
}

func diagnosticDetailString(ev *TurnDiagnosticEvent, key string) string {
	if ev == nil || ev.Details == nil {
		return ""
	}
	value, ok := ev.Details[key]
	if !ok || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func diagnosticDetailInt(ev *TurnDiagnosticEvent, key string) int {
	if ev == nil || ev.Details == nil {
		return 0
	}
	value, ok := ev.Details[key]
	if !ok || value == nil {
		return 0
	}
	return diagnosticToInt(value)
}

func diagnosticDetailStrings(ev *TurnDiagnosticEvent, key string) []string {
	if ev == nil || ev.Details == nil {
		return nil
	}
	value, ok := ev.Details[key]
	if !ok || value == nil {
		return nil
	}
	return diagnosticStringsFromAny(value)
}

func firstStringFromAny(value any) string {
	switch v := value.(type) {
	case []string:
		if len(v) > 0 {
			return strings.TrimSpace(v[0])
		}
	case []any:
		if len(v) > 0 {
			return strings.TrimSpace(fmt.Sprint(v[0]))
		}
	case string:
		return strings.TrimSpace(v)
	}
	return ""
}

func diagnosticStringsFromAny(value any) []string {
	switch v := value.(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			item = strings.TrimSpace(item)
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			text := strings.TrimSpace(fmt.Sprint(item))
			if text != "" {
				out = append(out, text)
			}
		}
		return out
	case string:
		text := strings.TrimSpace(v)
		if text == "" {
			return nil
		}
		return []string{text}
	default:
		text := strings.TrimSpace(fmt.Sprint(value))
		if text == "" {
			return nil
		}
		return []string{text}
	}
}

func appendLearningNarrative(base string, appliedLearning, learningCaptured, knowledgePromoted *TurnDiagnosticEvent) string {
	clauses := make([]string, 0, 2)
	if appliedLearning != nil {
		decision := diagnosticDetailString(appliedLearning, "retrieval_decision")
		scope := diagnosticDetailStrings(appliedLearning, "outcome_scope")
		scopeClause := ""
		if len(scope) > 0 {
			scopeClause = " across " + strings.Join(scope, ", ") + " outcomes"
		}
		switch decision {
		case "used":
			clauses = append(clauses, "The framework consulted prior procedural experience"+scopeClause+" before inference.")
		case "skipped":
			clauses = append(clauses, "The framework detected procedural uncertainty but skipped prior-experience retrieval.")
		}
	}
	if knowledgePromoted != nil {
		clauses = append(clauses, "Reusable procedural knowledge was promoted for future turns.")
	} else if learningCaptured != nil {
		patternCount := diagnosticDetailInt(learningCaptured, "pattern_count")
		if patternCount > 0 {
			clauses = append(clauses, fmt.Sprintf("The turn captured %d reusable outcome pattern(s) for future reuse.", patternCount))
		} else if promotion := diagnosticDetailString(learningCaptured, "promotion_state"); promotion != "" {
			clauses = append(clauses, "The turn was recorded as reusable experience for future tasks.")
		}
	}
	if len(clauses) == 0 {
		return base
	}
	if strings.TrimSpace(base) == "" {
		return strings.Join(clauses, " ")
	}
	return strings.TrimSpace(base) + " " + strings.Join(clauses, " ")
}

func needsDerivedNarrative(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}
	lower := strings.ToLower(trimmed)
	return strings.Contains(lower, "collecting evidence about request size") ||
		strings.Contains(lower, "turn diagnostics active")
}

func nonEmpty(value string, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func maxDiagnosticInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxDiagnosticFloat64(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func diagnosticsStatusFromEvents(events []TurnDiagnosticEvent) string {
	if diagnosticsEventsShowCleanGuardRecovery(events) {
		return diagStatusOK
	}
	for _, ev := range events {
		if diagnosticEventMarksTurnDegraded(ev) {
			return diagStatusDegraded
		}
	}
	return diagStatusOK
}

// finalTurnStatus derives the turn status from events, then applies the F-A3
// toolless-stall override: a turn that was OFFERED tools, executed NONE, PRODUCED NO
// ANSWER, and fired a liveness warning is a silent failure (the model stalled and took
// no action), which diagnosticsStatusFromEvents alone reports "ok" because
// stage_liveness_warning is excluded from degradation. Surface that as degraded
// (no-silent-failures). Guarded on BOTH the liveness signal AND the absence of a
// finalized answer so a legitimate no-tool direct answer — including a slow local model
// that trips the liveness timer while answering from recall — stays ok (RCA CC-1 fix).
func finalTurnStatus(summary TurnDiagnosticSummary, events []TurnDiagnosticEvent) string {
	status := diagnosticsStatusFromEvents(events)
	if status == diagStatusOK && toollessStallSilentFailure(summary, events) {
		return diagStatusDegraded
	}
	return status
}

// toollessStallSilentFailure reports whether a turn was offered tools, executed none,
// and PRODUCED NO ANSWER while a liveness warning fired — the true silent-failure
// signature (the model stalled and took no action).
//
// The answer-produced guard is the RCA CC-1 / F-A3 fix (confirmed live on prod): a
// slow local model answering a question DIRECTLY from recall or world-knowledge
// legitimately offers tools, calls none, and trips the liveness timer — yet finalizes
// a clean, correct, non-empty answer. Gating only on the liveness coincidence stamped
// those correct turns `degraded`, poisoning the quality tracker and feeding the
// self-reinforcing local-avoidance the foundation RCA targets. A turn that finalized a
// non-empty answer is NOT a stall regardless of the liveness timer; the coincidence
// only counts when NO answer was produced.
func toollessStallSilentFailure(summary TurnDiagnosticSummary, events []TurnDiagnosticEvent) bool {
	if summary.RequestTools == 0 || summary.ToolCallCount > 0 {
		return false
	}
	if finalizedAnswerNonEmpty(events) {
		return false
	}
	for _, ev := range events {
		if ev.Type == "stage_liveness_warning" {
			return true
		}
	}
	return false
}

// finalizedAnswerNonEmpty reports whether the turn's latest response_finalized event
// recorded a non-empty answer. Both finalize paths carry the length under their own
// key — the streaming path as content_len, the ReAct/inference path as selected_len —
// so either being positive proves the turn actually answered.
func finalizedAnswerNonEmpty(events []TurnDiagnosticEvent) bool {
	finalized := latestDiagnosticEvent(events, "response_finalized")
	if finalized == nil {
		return false
	}
	return diagnosticDetailInt(finalized, "content_len") > 0 ||
		diagnosticDetailInt(finalized, "selected_len") > 0
}

func diagnosticsEventsShowCleanGuardRecovery(events []TurnDiagnosticEvent) bool {
	hasRecoverableGuardRetry := false
	for _, ev := range events {
		if !diagnosticEventMarksTurnDegraded(ev) {
			continue
		}
		if ev.Type != "guard_retry_scheduled" {
			return false
		}
		hasRecoverableGuardRetry = true
	}
	if !hasRecoverableGuardRetry {
		return false
	}
	finalized := latestDiagnosticEvent(events, "response_finalized")
	if finalized == nil || finalized.Status != diagStatusOK {
		return false
	}
	return len(diagnosticDetailStrings(finalized, "guard_violations")) == 0
}

func diagnosticEventMarksTurnDegraded(ev TurnDiagnosticEvent) bool {
	if ev.Status != diagStatusError {
		return false
	}
	switch ev.Type {
	case "stage_liveness_warning":
		return false
	default:
		return true
	}
}
