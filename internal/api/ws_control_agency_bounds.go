// Code organization: dashboard WebSocket control handlers for Dreaming Phase 3
// agency scenario questionnaire bounds and inspiration proposal decisions.
package api

import (
	"context"
	"strings"
	"time"

	"kopos/internal/core"
	"kopos/internal/pipeline"
)

func agencyConfigFromDeps(deps WSHandlerDeps) core.AgencyConfig {
	if deps.Config != nil {
		return deps.Config.Agency
	}
	return core.DefaultConfig().Agency
}

// handleAgencyBoundsSnapshotControl returns the Decision C scenarios, saved operator bounds,
// pause state, pending inspiration proposals, and acceptance-rate stats.
func handleAgencyBoundsSnapshotControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, "request_id")
	if deps.Store == nil {
		return controlErrorWithRequest("agency.bounds.snapshot.error", "store_unavailable", "store is not available", nil, requestID)
	}
	snap, err := pipeline.GetAgencyBoundsSnapshot(ctx, deps.Store, agencyConfigFromDeps(deps))
	if err != nil {
		return controlErrorWithRequest("agency.bounds.snapshot.error", "snapshot_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type: "agency.bounds.snapshot.response",
		Data: map[string]any{
			"request_id": requestID,
			"paused":     snap.Paused,
			"scenarios":  snap.Scenarios,
			"bounds":     snap.Bounds,
			"proposals":  snap.Proposals,
			"stats":      snap.Stats,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleAgencyBoundsSaveControl validates and persists operator questionnaire answers into agency_bounds.
func handleAgencyBoundsSaveControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, "request_id")
	if deps.Store == nil {
		return controlErrorWithRequest("agency.bounds.save.error", "store_unavailable", "store is not available", nil, requestID)
	}
	rawAnswers, _ := cmd.Patch["answers"].(map[string]any)
	answers := make(map[string]string, len(rawAnswers))
	for k, v := range rawAnswers {
		if s, ok := v.(string); ok {
			answers[k] = s
		}
	}
	source := strings.TrimSpace(stringFromPatch(cmd.Patch, "source"))
	if source == "" {
		source = "questionnaire"
	}
	bounds, err := pipeline.SaveAgencyQuestionnaireAnswers(ctx, deps.Store, answers, source)
	if err != nil {
		return controlErrorWithRequest("agency.bounds.save.error", "invalid_bounds", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "agency.bounds.save.response",
		Data:      map[string]any{"request_id": requestID, "bounds": bounds},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleAgencyIdeaDecideControl records operator acceptance or rejection on a pending Phase 3 proposal.
func handleAgencyIdeaDecideControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, "request_id")
	if deps.Store == nil {
		return controlErrorWithRequest("agency.idea.decide.error", "store_unavailable", "store is not available", nil, requestID)
	}
	id := strings.TrimSpace(stringFromPatch(cmd.Patch, "id"))
	decision := strings.TrimSpace(stringFromPatch(cmd.Patch, "decision"))
	reason := strings.TrimSpace(stringFromPatch(cmd.Patch, "reason"))
	if id == "" || decision == "" {
		return controlErrorWithRequest("agency.idea.decide.error", "invalid_request", "id and decision are required", nil, requestID)
	}
	if err := pipeline.DecideInspirationIdea(ctx, deps.Store, agencyConfigFromDeps(deps), id, decision, reason); err != nil {
		return controlErrorWithRequest("agency.idea.decide.error", "decide_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "agency.idea.decide.response",
		Data:      map[string]any{"request_id": requestID, "id": id, "status": decision},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
