// Code organization: part of package llm. It owns the INFO line that names the route of each
// model call, split from service_attempt.go to honor the ~500-line cap.
package llm

import (
	"context"

	"github.com/rs/zerolog/log"
)

// logAttemptSend writes the INFO line that names where one model call goes. The agent loop logs
// "agent loop: sending LLM request" BEFORE routing, when the request usually names no model: the
// router picks the provider and model inside this service. Before this line the only INFO record
// of the route came after the call (the response line) or on failure, so a slow or hanging call
// showed "llm=unknown" and no route at all. One line per attempt, so each fallback attempt shows
// too, with the caller that sent it (a background caller is told apart from the turn).
func logAttemptSend(ctx context.Context, pm providerModel, req Request) {
	log.Info().
		Str("llm", pm.provider+"/"+pm.model).
		Str("provider", pm.provider).
		Str("model", pm.model).
		Str("llm_caller", callerTag(ctx)).
		Bool("no_escalate", req.NoEscalate).
		Dur("model_call_timeout", req.ModelCallTimeout).
		Int("tools", len(req.Tools)).
		Int("messages", len(req.Messages)).
		Msg("llm attempt: sending request")
}
