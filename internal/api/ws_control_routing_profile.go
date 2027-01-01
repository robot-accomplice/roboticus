// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"encoding/json"
	"time"

	"roboticus/internal/llm"
)

// handleRoutingProfileSetControl writes the operator's routing profile to its one home, the
// DB row the router loads, and applies it to the live router (KOP-437). The patch carries the
// six weights under the llm.RoutingProfile keys.
func handleRoutingProfileSetControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	if deps.LLM == nil || deps.LLM.Router() == nil || deps.Store == nil {
		return controlErrorWithRequest("routing.profile.error", "llm_unavailable", "LLM router is unavailable", nil, requestID)
	}
	var profile llm.RoutingProfile
	raw, err := json.Marshal(cmd.Patch)
	if err == nil {
		err = json.Unmarshal(raw, &profile)
	}
	if err != nil {
		return controlErrorWithRequest("routing.profile.error", "invalid_profile", "routing profile weights must be numbers: "+err.Error(), nil, requestID)
	}
	saved, err := llm.SaveRoutingProfile(ctx, deps.Store, deps.LLM.Router(), profile.Weights())
	if err != nil {
		return controlErrorWithRequest("routing.profile.error", "invalid_profile", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRouting)
	}
	return ServerMessage{
		Type:      "routing.profile.updated",
		Data:      map[string]any{wsFieldRequestID: requestID, "profile": llm.RoutingProfileOf(saved)},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
