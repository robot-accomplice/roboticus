// Code organization: part of package pipeline, split from turn_diagnostics_db.go (~500-line cap).
package pipeline

import (
	"fmt"
	"strings"
)

// diagnosticDerivation bundles the per-event signals derived once and shared by
// the user/operator narrative and primary-diagnosis builders. Extracted so each
// builder stays under the ~120-line function cap.
type diagnosticDerivation struct {
	attempts                []diagnosticAttemptInfo
	firstAttemptSucceeded   bool
	distinctRoutes          int
	guardRetry              *TurnDiagnosticEvent
	verifierRetry           *TurnDiagnosticEvent
	loopTermination         *TurnDiagnosticEvent
	replaySuppressed        *TurnDiagnosticEvent
	callNormalized          *TurnDiagnosticEvent
	callNormalizationFailed *TurnDiagnosticEvent
	appliedLearning         *TurnDiagnosticEvent
	learningCaptured        *TurnDiagnosticEvent
	knowledgePromoted       *TurnDiagnosticEvent
	guardName               string
	retryReason             string
	finalRoute              string
	hostClause              string
}

func deriveDiagnosticSignals(summary TurnDiagnosticSummary, events []TurnDiagnosticEvent) diagnosticDerivation {
	attempts := diagnosticAttemptsFromEvents(events)
	guardRetry := latestDiagnosticEvent(events, "guard_retry_scheduled")
	verifierRetry := latestDiagnosticEvent(events, "verifier_retry_scheduled")
	retryReason := diagnosticDetailString(guardRetry, "retry_reason")
	if retryReason == "" {
		retryReason = diagnosticDetailString(verifierRetry, "retry_reason")
	}
	hostClause := ""
	if pressure := strings.TrimSpace(summary.ResourcePressure); pressure != "" && pressure != "unknown" {
		hostClause = fmt.Sprintf(" Host pressure: %s.", pressure)
	}
	return diagnosticDerivation{
		attempts:                attempts,
		firstAttemptSucceeded:   len(attempts) > 0 && attempts[0].Status == diagStatusOK,
		distinctRoutes:          diagnosticDistinctRoutes(attempts),
		guardRetry:              guardRetry,
		verifierRetry:           verifierRetry,
		loopTermination:         latestDiagnosticEvent(events, "loop_terminated"),
		replaySuppressed:        latestDiagnosticEvent(events, "tool_call_replay_suppressed"),
		callNormalized:          latestDiagnosticEvent(events, "tool_call_normalized"),
		callNormalizationFailed: latestDiagnosticEvent(events, "tool_call_normalization_failed"),
		appliedLearning:         latestDiagnosticEvent(events, "applied_learning_retrieval_planned"),
		learningCaptured:        latestDiagnosticEvent(events, "procedural_learning_captured"),
		knowledgePromoted:       latestDiagnosticEvent(events, "procedural_knowledge_promoted"),
		guardName:               firstViolationName(guardRetry, latestDiagnosticEvent(events, "response_finalized")),
		retryReason:             retryReason,
		finalRoute:              diagnosticFinalRoute(summary, attempts),
		hostClause:              hostClause,
	}
}

func DeriveInterpretiveDiagnosticsSummary(summary TurnDiagnosticSummary, events []TurnDiagnosticEvent) TurnDiagnosticSummary {
	if !needsDerivedNarrative(summary.UserNarrative) && !needsDerivedNarrative(summary.OperatorNarrative) {
		return summary
	}
	d := deriveDiagnosticSignals(summary, events)

	userNarrative := summary.UserNarrative
	if needsDerivedNarrative(userNarrative) {
		userNarrative = deriveUserNarrative(summary, d)
	}

	operatorNarrative := summary.OperatorNarrative
	if needsDerivedNarrative(operatorNarrative) {
		operatorNarrative = deriveOperatorNarrative(summary, d)
	}

	summary = applyPrimaryDiagnosis(summary, d)
	summary.UserNarrative = userNarrative
	summary.OperatorNarrative = operatorNarrative
	return summary
}

// deriveUserNarrative builds the user-facing turn narrative from derived
// signals. Extracted verbatim from DeriveInterpretiveDiagnosticsSummary.
func deriveUserNarrative(summary TurnDiagnosticSummary, d diagnosticDerivation) string {
	attempts := d.attempts
	firstAttemptSucceeded := d.firstAttemptSucceeded
	distinctRoutes := d.distinctRoutes
	guardRetry := d.guardRetry
	loopTermination := d.loopTermination
	replaySuppressed := d.replaySuppressed
	callNormalized := d.callNormalized
	callNormalizationFailed := d.callNormalizationFailed
	appliedLearning := d.appliedLearning
	learningCaptured := d.learningCaptured
	knowledgePromoted := d.knowledgePromoted
	guardName := d.guardName
	retryReason := d.retryReason
	finalRoute := d.finalRoute
	hostClause := d.hostClause
	var userNarrative string
	{
		switch {
		case callNormalizationFailed != nil:
			toolName := diagnosticDetailString(callNormalizationFailed, "tool_name")
			if toolName == "" {
				toolName = "the requested tool"
			}
			reason := diagnosticDetailString(callNormalizationFailed, "reason")
			disposition := diagnosticDetailString(callNormalizationFailed, "disposition")
			if reason == "" {
				reason = "the structured arguments could not be normalized safely"
			}
			userNarrative = fmt.Sprintf("The framework rejected a malformed %s call before execution because %s. normalization=%s.%s", toolName, reason, nonEmpty(disposition, "unknown"), hostClause)
		case callNormalized != nil:
			toolName := diagnosticDetailString(callNormalized, "tool_name")
			if toolName == "" {
				toolName = "the requested tool"
			}
			transformer := diagnosticDetailString(callNormalized, "transformer")
			userNarrative = fmt.Sprintf("The framework repaired malformed %s arguments before execution using %s, and the turn then continued on %s.%s", toolName, nonEmpty(transformer, "the normalization pipeline"), finalRoute, hostClause)
		case replaySuppressed != nil || summary.ReplaySuppressionCount > 0:
			protectedResource := diagnosticDetailString(replaySuppressed, "protected_resource")
			toolName := diagnosticDetailString(replaySuppressed, "tool_name")
			if toolName == "" {
				toolName = "the side-effecting tool"
			}
			subject := toolName
			if protectedResource != "" {
				subject = protectedResource
			}
			replayReason := diagnosticDetailString(replaySuppressed, "reason")
			if replayReason == "" {
				replayReason = "a prior successful execution made the duplicate call replay-risky"
			}
			userNarrative = fmt.Sprintf("The turn completed after the framework suppressed %d duplicate replay-risky tool call(s). %s was not executed again because %s.%s",
				maxDiagnosticInt(summary.ReplaySuppressionCount, boolToInt(replaySuppressed != nil)),
				subject,
				replayReason,
				hostClause)
		case loopTermination != nil && diagnosticDetailString(loopTermination, "reason_code") == "same_route_no_progress":
			userNarrative = fmt.Sprintf("The framework stopped repeated same-route attempts on %s because they were not making progress.%s", finalRoute, hostClause)
		case loopTermination != nil && diagnosticDetailString(loopTermination, "reason_code") == "exploratory_tool_churn":
			toolName := diagnosticDetailString(loopTermination, "tool_name")
			if toolName == "" {
				toolName = "a read-only tool"
			}
			userNarrative = fmt.Sprintf("The framework stopped this direct execution turn because it kept using %s to gather context without taking action.%s", toolName, hostClause)
		case len(attempts) > 1 && firstAttemptSucceeded && guardRetry != nil:
			guardClause := "a post-response guard forced another attempt"
			if guardName != "" {
				guardClause = guardName + " forced another attempt"
			}
			reasonClause := ""
			if retryReason != "" {
				reasonClause = " (" + retryReason + ")"
			}
			routeClause := "The same route was retried."
			if distinctRoutes > 1 {
				routeClause = "The route widened after the retry."
			}
			outcomeClause := fmt.Sprintf("The turn finished %s on %s.", nonEmpty(summary.Status, "unknown"), finalRoute)
			userNarrative = fmt.Sprintf("The first attempt succeeded, but %s%s. %s %s", guardClause, reasonClause, routeClause, outcomeClause)
		case summary.FallbackCount > 0 || distinctRoutes > 1:
			userNarrative = fmt.Sprintf("The initial route was not enough, so the system widened to fallback and finished %s on %s.", nonEmpty(summary.Status, "unknown"), finalRoute)
		case strings.EqualFold(summary.Status, diagStatusOK) && len(attempts) <= 1:
			userNarrative = fmt.Sprintf("The turn completed cleanly on %s with no recovery path triggered.", finalRoute)
		default:
			userNarrative = fmt.Sprintf("The turn finished %s on %s after %d attempt(s).%s", nonEmpty(summary.Status, "unknown"), finalRoute, maxDiagnosticInt(len(attempts), summary.InferenceAttempts), hostClause)
		}
		userNarrative = appendLearningNarrative(userNarrative, appliedLearning, learningCaptured, knowledgePromoted)
	}
	return userNarrative
}

// deriveOperatorNarrative builds the operator-facing structured key=value
// narrative from derived signals. Extracted verbatim from
// DeriveInterpretiveDiagnosticsSummary.
func deriveOperatorNarrative(summary TurnDiagnosticSummary, d diagnosticDerivation) string {
	attempts := d.attempts
	firstAttemptSucceeded := d.firstAttemptSucceeded
	distinctRoutes := d.distinctRoutes
	guardRetry := d.guardRetry
	verifierRetry := d.verifierRetry
	loopTermination := d.loopTermination
	replaySuppressed := d.replaySuppressed
	callNormalized := d.callNormalized
	callNormalizationFailed := d.callNormalizationFailed
	appliedLearning := d.appliedLearning
	learningCaptured := d.learningCaptured
	knowledgePromoted := d.knowledgePromoted
	guardName := d.guardName
	retryReason := d.retryReason
	finalRoute := d.finalRoute
	var operatorNarrative string
	{
		parts := []string{
			fmt.Sprintf("status=%s", nonEmpty(summary.Status, "unknown")),
			fmt.Sprintf("attempts=%d", maxDiagnosticInt(len(attempts), summary.InferenceAttempts)),
			fmt.Sprintf("route=%s", finalRoute),
		}
		if firstAttemptSucceeded {
			parts = append(parts, "first_attempt=ok")
		}
		if guardName != "" {
			parts = append(parts, "guard="+guardName)
		}
		if loopTermination != nil {
			if reason := diagnosticDetailString(loopTermination, "reason_code"); reason != "" {
				parts = append(parts, "termination_cause="+reason)
			}
			if streak := diagnosticDetailInt(loopTermination, "exploration_streak"); streak > 0 {
				parts = append(parts, fmt.Sprintf("exploration_streak=%d", streak))
			}
			if toolName := diagnosticDetailString(loopTermination, "tool_name"); toolName != "" {
				parts = append(parts, "blocked_tool="+toolName)
			}
		}
		if callNormalizationFailed != nil {
			if toolName := diagnosticDetailString(callNormalizationFailed, "tool_name"); toolName != "" {
				parts = append(parts, "normalization_tool="+toolName)
			}
			if disposition := diagnosticDetailString(callNormalizationFailed, "disposition"); disposition != "" {
				parts = append(parts, "normalization="+disposition)
			}
			if transformer := diagnosticDetailString(callNormalizationFailed, "transformer"); transformer != "" {
				parts = append(parts, "normalizer="+transformer)
			}
		} else if callNormalized != nil {
			if toolName := diagnosticDetailString(callNormalized, "tool_name"); toolName != "" {
				parts = append(parts, "normalized_tool="+toolName)
			}
			if transformer := diagnosticDetailString(callNormalized, "transformer"); transformer != "" {
				parts = append(parts, "normalizer="+transformer)
			}
			if fidelity := diagnosticDetailString(callNormalized, "fidelity"); fidelity != "" {
				parts = append(parts, "normalization_fidelity="+fidelity)
			}
		}
		if retryReason != "" {
			parts = append(parts, "retry_reason="+retryReason)
		}
		if distinctRoutes > 0 {
			parts = append(parts, fmt.Sprintf("distinct_routes=%d", distinctRoutes))
		}
		if summary.FallbackCount > 0 {
			parts = append(parts, fmt.Sprintf("fallbacks=%d", summary.FallbackCount))
		}
		if summary.VerifierRetryCount > 0 || verifierRetry != nil {
			parts = append(parts, fmt.Sprintf("verifier_retries=%d", maxDiagnosticInt(summary.VerifierRetryCount, boolToInt(verifierRetry != nil))))
		}
		if summary.ReplaySuppressionCount > 0 || replaySuppressed != nil {
			parts = append(parts, fmt.Sprintf("replay_suppressions=%d", maxDiagnosticInt(summary.ReplaySuppressionCount, boolToInt(replaySuppressed != nil))))
		}
		if summary.GuardRetryCount > 0 || guardRetry != nil {
			parts = append(parts, fmt.Sprintf("guard_retries=%d", maxDiagnosticInt(summary.GuardRetryCount, boolToInt(guardRetry != nil))))
		}
		if strings.TrimSpace(summary.ResourcePressure) != "" {
			parts = append(parts, "resource_pressure="+summary.ResourcePressure)
		}
		if appliedLearning != nil {
			if decision := diagnosticDetailString(appliedLearning, "retrieval_decision"); decision != "" {
				parts = append(parts, "applied_learning="+decision)
			}
			if tiers := diagnosticDetailStrings(appliedLearning, "required_memory_tiers"); len(tiers) > 0 {
				parts = append(parts, "learning_tiers="+strings.Join(tiers, ","))
			}
			if scope := diagnosticDetailStrings(appliedLearning, "outcome_scope"); len(scope) > 0 {
				parts = append(parts, "learning_scope="+strings.Join(scope, ","))
			}
		}
		if knowledgePromoted != nil {
			parts = append(parts, "learning_promotion=promoted")
			if patterns := diagnosticDetailStrings(knowledgePromoted, "reusable_outcome_patterns"); len(patterns) > 0 {
				parts = append(parts, fmt.Sprintf("outcome_patterns=%d", len(patterns)))
			}
		} else if learningCaptured != nil {
			if promotion := diagnosticDetailString(learningCaptured, "promotion_state"); promotion != "" {
				parts = append(parts, "learning_promotion="+promotion)
			}
			if patterns := diagnosticDetailInt(learningCaptured, "pattern_count"); patterns > 0 {
				parts = append(parts, fmt.Sprintf("outcome_patterns=%d", patterns))
			}
		}
		operatorNarrative = strings.Join(parts, "; ")
	}
	return operatorNarrative
}

// applyPrimaryDiagnosis fills PrimaryDiagnosis/DiagnosisConfidence from the
// derived signals when no diagnosis was already set. Extracted verbatim from
// DeriveInterpretiveDiagnosticsSummary.
func applyPrimaryDiagnosis(summary TurnDiagnosticSummary, d diagnosticDerivation) TurnDiagnosticSummary {
	guardRetry := d.guardRetry
	verifierRetry := d.verifierRetry
	loopTermination := d.loopTermination
	replaySuppressed := d.replaySuppressed
	callNormalized := d.callNormalized
	callNormalizationFailed := d.callNormalizationFailed
	if strings.TrimSpace(summary.PrimaryDiagnosis) == "" {
		switch {
		case guardRetry != nil:
			summary.PrimaryDiagnosis = "guard_retry_recovered"
			summary.DiagnosisConfidence = maxDiagnosticFloat64(summary.DiagnosisConfidence, 0.83)
		case verifierRetry != nil:
			summary.PrimaryDiagnosis = "verifier_retry_recovered"
			summary.DiagnosisConfidence = maxDiagnosticFloat64(summary.DiagnosisConfidence, 0.78)
		case replaySuppressed != nil || summary.ReplaySuppressionCount > 0:
			summary.PrimaryDiagnosis = "side_effect_replay_suppressed"
			summary.DiagnosisConfidence = maxDiagnosticFloat64(summary.DiagnosisConfidence, 0.86)
		case loopTermination != nil:
			if reason := diagnosticDetailString(loopTermination, "reason_code"); reason != "" {
				summary.PrimaryDiagnosis = reason
				summary.DiagnosisConfidence = maxDiagnosticFloat64(summary.DiagnosisConfidence, 0.82)
			}
		case callNormalizationFailed != nil:
			summary.PrimaryDiagnosis = "tool_call_normalization_failed"
			summary.DiagnosisConfidence = maxDiagnosticFloat64(summary.DiagnosisConfidence, 0.86)
		case callNormalized != nil:
			summary.PrimaryDiagnosis = "tool_call_normalized"
			summary.DiagnosisConfidence = maxDiagnosticFloat64(summary.DiagnosisConfidence, 0.74)
		}
	}
	return summary
}
