package pipeline

import (
	"encoding/json"
	"errors"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/turndiag"
)

func TerminalFailureRecommendations(err error, summary turndiag.TurnDiagnosticSummary) []turndiag.TurnRecommendation {
	if err == nil {
		return nil
	}
	lower := strings.ToLower(err.Error())
	subject := diagnosticFailureSubject(summary)

	switch {
	case isNoModelConfiguredFailure(lower):
		return []turndiag.TurnRecommendation{terminalRecommendation(
			"model_configuration",
			subject,
			"no_model_configured",
			0.94,
			"Configure a primary model in Roboticus Settings, or run `roboticus config set models.primary <provider/model>`.",
			map[string]any{"action": "open_settings", "section": "models"},
		)}
	case errors.Is(err, core.ErrCreditExhausted):
		return []turndiag.TurnRecommendation{terminalRecommendation(
			"provider_funding",
			subject,
			"provider_credit_exhausted",
			0.91,
			"Add credits for "+subject+", or switch to another configured model.",
			map[string]any{"action": "review_provider_billing", "provider": summary.FinalProvider},
		)}
	case errors.Is(err, core.ErrUnauthorized):
		return []turndiag.TurnRecommendation{terminalRecommendation(
			"permission_recovery",
			subject,
			"provider_or_integration_access_rejected",
			0.88,
			"Check credentials and permissions for "+subject+", then retry.",
			map[string]any{"action": "review_credentials", "provider": summary.FinalProvider},
		)}
	case errors.Is(err, core.ErrRateLimited):
		return []turndiag.TurnRecommendation{terminalRecommendation(
			"provider_retry",
			subject,
			"provider_rate_limited",
			0.82,
			"Wait briefly and retry, or switch to another configured model.",
			map[string]any{"action": "retry_or_switch_model", "provider": summary.FinalProvider},
		)}
	case strings.Contains(lower, "assistant message with") && strings.Contains(lower, "tool_calls"):
		return []turndiag.TurnRecommendation{terminalRecommendation(
			"runtime_repair",
			subject,
			"tool_handoff_failed",
			0.86,
			"No user action is required. Retry after the runtime has repaired the tool handoff path.",
			map[string]any{"action": "runtime_repair_required", "component": "tool_handoff"},
		)}
	default:
		return nil
	}
}

func terminalRecommendation(kind, subject, reason string, confidence float64, userExplanation string, payload map[string]any) turndiag.TurnRecommendation {
	payloadJSON := ""
	if len(payload) > 0 {
		if buf, err := json.Marshal(payload); err == nil {
			payloadJSON = string(buf)
		}
	}
	return turndiag.TurnRecommendation{
		Kind:                kind,
		Subject:             subject,
		ReasonCode:          reason,
		Confidence:          confidence,
		UserExplanation:     userExplanation,
		OperatorExplanation: reason + " on " + subject,
		ApplyPayloadJSON:    payloadJSON,
	}
}

func diagnosticFailureSubject(summary turndiag.TurnDiagnosticSummary) string {
	switch {
	case strings.TrimSpace(summary.FinalProvider) != "" && strings.TrimSpace(summary.FinalModel) != "":
		return summary.FinalProvider + "/" + summary.FinalModel
	case strings.TrimSpace(summary.FinalProvider) != "":
		return summary.FinalProvider
	case strings.TrimSpace(summary.FinalModel) != "":
		return summary.FinalModel
	default:
		return "the selected route"
	}
}
