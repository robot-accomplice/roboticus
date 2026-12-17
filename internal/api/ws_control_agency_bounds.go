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
	if cfg := deps.CurrentConfig(); cfg != nil {
		return cfg.Agency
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
			"request_id":     requestID,
			"paused":         snap.Paused,
			"scenarios":      snap.Scenarios,
			"bounds":         snap.Bounds,
			"proposals":      snap.Proposals,
			"stats":          snap.Stats,
			"confirmations":  snap.Confirmations,
			"grant_requests": snap.GrantRequests,
			"rule_proposals": snap.RuleProposals,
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

// handleAgencyDecisionAnswerControl confirms or declines a decision that asked for confirmation.
func handleAgencyDecisionAnswerControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, "request_id")
	if deps.AnswerAgencyDecision == nil {
		return controlErrorWithRequest("agency.decision.answer.error", "unavailable", "the agency runtime cannot answer decisions here", nil, requestID)
	}
	id := strings.TrimSpace(stringFromPatch(cmd.Patch, "id"))
	answer := strings.TrimSpace(stringFromPatch(cmd.Patch, "answer"))
	if id == "" || (answer != "confirm" && answer != "decline") {
		return controlErrorWithRequest("agency.decision.answer.error", "invalid_request", "id and answer (confirm or decline) are required", nil, requestID)
	}
	text, err := deps.AnswerAgencyDecision(ctx, id, answer == "confirm", strings.TrimSpace(stringFromPatch(cmd.Patch, "reason")))
	if err != nil {
		return controlErrorWithRequest("agency.decision.answer.error", "answer_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{Type: "agency.decision.answer.response", Data: map[string]any{"request_id": requestID, "id": id, "message": text}, Timestamp: time.Now().UTC().Format(time.RFC3339)}
}

// handleAgencyGrantAnswerControl grants or denies the agent's request to act alone in one class.
func handleAgencyGrantAnswerControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, "request_id")
	if deps.Store == nil {
		return controlErrorWithRequest("agency.grant.answer.error", "store_unavailable", "store is not available", nil, requestID)
	}
	id := strings.TrimSpace(stringFromPatch(cmd.Patch, "id"))
	answer := strings.TrimSpace(stringFromPatch(cmd.Patch, "answer"))
	if id == "" || (answer != "grant" && answer != "deny") {
		return controlErrorWithRequest("agency.grant.answer.error", "invalid_request", "id and answer (grant or deny) are required", nil, requestID)
	}
	text, err := pipeline.AnswerGrantRequest(ctx, deps.Store, id, answer == "grant", stringFromPatch(cmd.Patch, "reason"))
	if err != nil {
		return controlErrorWithRequest("agency.grant.answer.error", "answer_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{Type: "agency.grant.answer.response", Data: map[string]any{"request_id": requestID, "id": id, "message": text}, Timestamp: time.Now().UTC().Format(time.RFC3339)}
}

// handleAgencyGrantRevokeControl takes back the grant of one class.
func handleAgencyGrantRevokeControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, "request_id")
	if deps.Store == nil {
		return controlErrorWithRequest("agency.grant.revoke.error", "store_unavailable", "store is not available", nil, requestID)
	}
	class := strings.TrimSpace(stringFromPatch(cmd.Patch, "action_class"))
	if class == "" {
		return controlErrorWithRequest("agency.grant.revoke.error", "invalid_request", "action_class is required", nil, requestID)
	}
	if err := pipeline.RevokeGrant(ctx, deps.Store, class, "revoked in dashboard"); err != nil {
		return controlErrorWithRequest("agency.grant.revoke.error", "revoke_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{Type: "agency.grant.revoke.response", Data: map[string]any{"request_id": requestID, "action_class": class}, Timestamp: time.Now().UTC().Format(time.RFC3339)}
}

// handleAgencyRuleAnswerControl confirms or declines a conversational agency-rule proposal.
func handleAgencyRuleAnswerControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, "request_id")
	if deps.Store == nil {
		return controlErrorWithRequest("agency.rule.answer.error", "store_unavailable", "store is not available", nil, requestID)
	}
	id := strings.TrimSpace(stringFromPatch(cmd.Patch, "id"))
	answer := strings.TrimSpace(stringFromPatch(cmd.Patch, "answer"))
	if id == "" || (answer != "confirm" && answer != "decline") {
		return controlErrorWithRequest("agency.rule.answer.error", "invalid_request", "id and answer (confirm or decline) are required", nil, requestID)
	}
	text, err := pipeline.AnswerRuleProposal(ctx, deps.Store, id, answer == "confirm", stringFromPatch(cmd.Patch, "reason"))
	if err != nil {
		return controlErrorWithRequest("agency.rule.answer.error", "answer_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicAgency)
	}
	return ServerMessage{Type: "agency.rule.answer.response", Data: map[string]any{"request_id": requestID, "id": id, "message": text}, Timestamp: time.Now().UTC().Format(time.RFC3339)}
}
