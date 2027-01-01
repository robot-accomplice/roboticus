// Code organization: per-turn retry cost ceiling, split from turn_diagnostics.go
// (~500-line cap). Implements Rule 7 (token budgets are not advisory): bound the
// provider tokens a single turn may spend on retry cycles (guard retries,
// react-loop retries / provider fallbacks) and FAIL CLOSED on
// breach rather than spinning more paid calls.
package turndiag

import (
	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/retrypolicy"
)

// defaultPerTurnRetryTokenCeiling is the maximum input+output tokens a single
// turn may spend on retry-cycle model attempts before further retries are
// refused. It is a named ceiling, not a magic literal, so it can be located,
// reasoned about, and tuned in one place.
//
// Sizing rationale: a normal turn's retry budget is a few repair re-inferences.
// At ~2 bounded guard retries, each a full repair inference
// over a heavy turn's context, the legitimate ceiling is on the order of tens of
// thousands of tokens. 60000 leaves ample room for those legitimate repairs while
// catching a runaway retry/fallback storm long before it becomes the kind of
// fruitless retry-cycle spend the operator is cost-sensitive about. Tuned high
// enough that no legitimate bounded retry path is cut short.
const defaultPerTurnRetryTokenCeiling = 60000

// RetryTokenSpend returns the accumulated input+output tokens spent on
// retry-cycle model attempts (guard repair, provider fallback)
// so far this turn. It is the observable the per-turn retry cost ceiling gates
// on (Rule 7).
func (r *TurnDiagnosticsRecorder) RetryTokenSpend() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.retryTokenSpend
}

// retryTokenCeilingBreached reports whether the per-turn retry token spend has
// reached or exceeded the ceiling. A nil recorder never breaches (no spend is
// observable), so the gate is a no-op in contexts without diagnostics.
func retryTokenCeilingBreached(dr *TurnDiagnosticsRecorder) bool {
	if dr == nil {
		return false
	}
	return dr.RetryTokenSpend() >= defaultPerTurnRetryTokenCeiling
}

// recordRetryTokenCeilingBreach surfaces the breach as a Rule-14
// turn_diagnostic_event so a fail-closed turn is diagnosable from recorded state
// (which retry stage hit the ceiling, the spend, the ceiling). It does not store;
// the caller stores diagnostics on its own seam, consistent with the surrounding
// retry sites.
func recordRetryTokenCeilingBreach(dr *TurnDiagnosticsRecorder, retryStage string) {
	if dr == nil {
		return
	}
	dr.RecordEvent("retry_token_ceiling_breached", "warning",
		"per-turn retry token ceiling reached; further retries refused",
		"This turn had already spent its allowed retry budget on earlier repair attempts, so the system stopped retrying and returned the best available answer instead of spending more on paid model calls.",
		map[string]any{
			"retry_stage":       retryStage,
			"retry_token_spend": dr.RetryTokenSpend(),
			"ceiling":           defaultPerTurnRetryTokenCeiling,
		},
	)
}

// GuardRetryDecisionWithCostCeiling wraps decideGuardRetryAfterProgress with a
// fail-closed per-turn retry cost ceiling. It is the production guard-retry
// decision: when the turn has already spent its retry token budget on earlier
// repair attempts, it refuses the next retry (Allow=false) and surfaces the
// breach, so the retry loop preserves the best-available answer instead of
// spinning another paid model call. Otherwise it defers to the normal
// after-progress decision. A nil recorder never breaches, so non-diagnostic
// contexts behave exactly as before.
func GuardRetryDecisionWithCostCeiling(dr *TurnDiagnosticsRecorder) func(guards.ApplyResult, *guards.GuardContext) retrypolicy.RetryDisposition {
	return func(result guards.ApplyResult, ctx *guards.GuardContext) retrypolicy.RetryDisposition {
		if retryTokenCeilingBreached(dr) {
			recordRetryTokenCeilingBreach(dr, "guard")
			return retrypolicy.RetryDisposition{
				Allow:  false,
				Reason: "per-turn retry token ceiling reached; preserved best-available answer instead of spending more on paid retries",
			}
		}
		return retrypolicy.DecideGuardRetryAfterProgress(result, ctx)
	}
}

// modelCallPurposeIsRetry reports whether a model_call_purpose denotes a
// retry-cycle paid call (a repair re-inference or a provider fallback), as
// opposed to the initial answer or an in-answer multi-step follow-up.
func modelCallPurposeIsRetry(purpose string) bool {
	switch purpose {
	case "guard_repair", "provider_fallback":
		return true
	default:
		return false
	}
}
