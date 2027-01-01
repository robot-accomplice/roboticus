package llm

import (
	"context"
	"errors"
	"strings"
	"time"

	"roboticus/internal/core"
)

type InferenceObserver interface {
	RecordEvent(eventType, status, operatorSummary, userSummary string, details map[string]any) string
	RecordTimedEvent(eventType, status, operatorSummary, userSummary string, started time.Time, parentEventID string, details map[string]any) string
	SetSummaryField(key string, value any)
	IncrementSummaryCounter(key string, delta int)
}

type inferenceObserverKey struct{}

func WithInferenceObserver(ctx context.Context, observer InferenceObserver) context.Context {
	if observer == nil {
		return ctx
	}
	return context.WithValue(ctx, inferenceObserverKey{}, observer)
}

func InferenceObserverFromContext(ctx context.Context) InferenceObserver {
	return inferenceObserverFromContext(ctx)
}

func inferenceObserverFromContext(ctx context.Context) InferenceObserver {
	if ctx == nil {
		return nil
	}
	v := ctx.Value(inferenceObserverKey{})
	if v == nil {
		return nil
	}
	obs, _ := v.(InferenceObserver)
	return obs
}

func classifyInferenceError(err error) (string, string) {
	if err == nil {
		return "", "low"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, core.ErrUnauthorized) ||
		strings.Contains(msg, "unauthorized") ||
		strings.Contains(msg, "authentication fails") ||
		strings.Contains(msg, "authentication failed") ||
		strings.Contains(msg, "invalid api key") ||
		strings.Contains(msg, "invalid_api_key") ||
		strings.Contains(msg, "permission denied"):
		return "provider_authentication_failure", "high"
	case strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "timeout") ||
		strings.Contains(msg, "client.timeout") ||
		strings.Contains(msg, "awaiting headers"):
		return "provider_timeout", "high"
	case ProviderContractErrorSignature(msg):
		return "invalid_request", "high"
	case inferenceCreditExhausted(msg):
		return "provider_credit_exhausted", "high"
	case strings.Contains(msg, "no providers available") ||
		strings.Contains(msg, "no provider available") ||
		strings.Contains(msg, "no eligible provider") ||
		strings.Contains(msg, "no eligible model"):
		return "provider_selection_failure", "high"
	case strings.Contains(msg, "circuit breaker open") ||
		strings.Contains(msg, "circuit breaker force-opened"):
		return "provider_circuit_open", "high"
	case strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "no such host"):
		return "provider_unreachable", "high"
	case strings.Contains(msg, "model not found") ||
		strings.Contains(msg, "model unavailable") ||
		strings.Contains(msg, "model is unavailable") ||
		strings.Contains(msg, "not installed"):
		return "model_unavailable", "high"
	case strings.Contains(msg, "model runner has unexpectedly stopped") ||
		strings.Contains(msg, "runner") ||
		strings.Contains(msg, "process exited") ||
		strings.Contains(msg, "signal: killed") ||
		strings.Contains(msg, "out of memory") ||
		strings.Contains(msg, "oom"):
		return "model_runner_stopped", "high"
	case strings.Contains(msg, "500") ||
		strings.Contains(msg, "502") ||
		strings.Contains(msg, "503") ||
		strings.Contains(msg, "504") ||
		strings.Contains(msg, "internal error") ||
		strings.Contains(msg, "server error"):
		return "provider_server_error", "high"
	default:
		return "provider_error", "medium"
	}
}

func inferenceCreditExhausted(msg string) bool {
	return strings.Contains(msg, "credit exhausted") ||
		strings.Contains(msg, "credits exhausted") ||
		strings.Contains(msg, "insufficient balance") ||
		strings.Contains(msg, "insufficient_quota") ||
		strings.Contains(msg, "exceeded_current_quota") ||
		strings.Contains(msg, "exceeded quota") ||
		strings.Contains(msg, "current quota") ||
		strings.Contains(msg, "no tokens left") ||
		strings.Contains(msg, "account_suspended")
}

// DiagnosisLocalModelResourceInstability is the primary_diagnosis a turn records when a
// local model attempt times out or the runner stops — the framework's own conclusion that
// the host was resource-unstable that turn. Exported so the autonomic mechanic can
// aggregate it from turn_diagnostics without re-typing the literal (single source of truth).
const DiagnosisLocalModelResourceInstability = "local_model_resource_instability"

func inferPrimaryDiagnosis(reasonCode string) string {
	switch reasonCode {
	case "provider_timeout", "model_runner_stopped":
		return DiagnosisLocalModelResourceInstability
	case "invalid_request":
		return "provider_contract_rejected"
	case "provider_selection_failure":
		return "provider_selection_blocked"
	case "provider_credit_exhausted":
		return "provider_credit_exhausted"
	case "provider_authentication_failure":
		return "provider_access_rejected"
	case "provider_circuit_open":
		return "provider_circuit_breaker_open"
	case "provider_unreachable", "model_unavailable":
		return "provider_or_model_unavailable"
	case "provider_server_error":
		return "provider_boundary_error"
	default:
		return "inference_path_degraded"
	}
}
