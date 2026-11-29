// Code organization: part of package llm, split from service_complete.go (~500-line cap).

package llm

import (
	"fmt"
	"kopos/internal/core"
)

// RequestTokens estimates the size of a FINISHED request: every message plus every tool
// definition, measured with the same estimator the footprint uses.
//
// It is the cheap counterpart of RequestContextFootprint, which measures the same bytes but also
// builds per-message attribution for the dashboard. The two must agree; a test asserts it.
func RequestTokens(req *Request) int {
	if req == nil {
		return 0
	}
	total := 0
	for _, msg := range req.Messages {
		tokens := EstimateTokens(messageTextForFootprint(msg))
		if tokens == 0 && (len(msg.ToolCalls) > 0 || msg.ToolCallID != "") {
			tokens = 1
		}
		total += tokens
	}
	for _, detail := range toolDefinitionDetails(req.Tools) {
		total += detail.Tokens
	}
	return total
}

// guardContextCapacity refuses a request that is larger than the route's context window, BEFORE
// the request is dispatched. It returns nil when the request fits, or when the window is unknown.
//
// KOP-201. Recorded failure, ~/.kopos/state.db turn_diagnostic_events, turn
// 0b059fbf0e0c43c7ba909d0075e5bf5e:
//
//	{"error":{"code":400,"message":"request (549666 tokens) exceeds the available context size
//	(16384 tokens) ...","type":"exceed_context_size_error"}}
//
// The provider did the arithmetic the framework never did. The window fed the turn's input
// budget, but a sub-request built outside the ContextBuilder never passed through that budget, so
// nothing measured it against the window again before it went out.
//
// The check sits per CANDIDATE, not once per chain: the window is a property of the route, so a
// request that overflows a 16384-token local host can still fit the 200000-token cloud fallback.
// Refusing the candidate and continuing preserves the fallback the provider's own 400 produced,
// minus the round trip.
//
// An UNKNOWN window (0) dispatches. Refusing there would be guessing, and the table returns 0 for
// every model it does not recognize.
func (s *Service) guardContextCapacity(req *Request, pm providerModel) error {
	route := pm.provider + "/" + pm.model
	window, source := ClampContextWindow(
		ContextWindowForModel(pm.model),
		s.bundledChatCtxSize,
		s.RouteServedByLocalChatHost(route),
	)
	if window <= 0 {
		return nil
	}
	tokens := RequestTokens(req)
	if tokens <= window {
		return nil
	}
	return core.NewError(core.ErrContextCapacity, fmt.Sprintf(
		"request (%d estimated tokens) exceeds the context window of %s (%d tokens, source %s)",
		tokens, route, window, source))
}

// recordContextCapacityRefusal puts a pre-dispatch refusal in the turn trail (Rule 13).
//
// Without it the guard is invisible in recorded state: the candidate would simply not appear, and
// an RCA reader could not tell a route that was refused for size from a route that was never in
// the chain. The event carries the two numbers that decided it.
func recordContextCapacityRefusal(obs InferenceObserver, pm providerModel, err error, hasFallbackRemaining bool) {
	if obs == nil {
		return
	}
	obs.RecordEvent("context_capacity_refused", "warning",
		"request refused before dispatch: larger than the route's context window",
		"The system did not send a request that the model could not accept.",
		map[string]any{
			"provider":           pm.provider,
			"model":              pm.model,
			"reason_code":        "context_window_exceeded_predispatch",
			"detail":             err.Error(),
			"fallback_remaining": hasFallbackRemaining,
		},
	)
}
