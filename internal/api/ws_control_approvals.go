package api

import (
	"context"
	"strings"
	"time"
)

// handleApprovalDecideControl resolves a pending tool approval from the dashboard over WebSocket
// so the SPA never depends on direct REST calls for approvals.
func handleApprovalDecideControl(_ context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	if deps.Approvals == nil {
		return controlErrorWithRequest("approvals.decide.error", "approvals_unavailable", "approval manager is not available", nil, requestID)
	}
	id := strings.TrimSpace(stringFromPatch(cmd.Patch, "id"))
	if id == "" {
		return controlErrorWithRequest("approvals.decide.error", wsErrInvalidRequest, "approval id is required", nil, requestID)
	}
	decision := strings.ToLower(strings.TrimSpace(stringFromPatch(cmd.Patch, "decision")))
	reason := strings.TrimSpace(stringFromPatch(cmd.Patch, "reason"))
	var err error
	switch decision {
	case "approve":
		err = deps.Approvals.Approve(id, reviewDecidedByDashboard)
	case "deny", "decline", "reject":
		if reason == "" {
			reason = "Declined in dashboard"
		}
		err = deps.Approvals.Deny(id, reviewDecidedByDashboard, reason)
	default:
		return controlErrorWithRequest("approvals.decide.error", wsErrInvalidRequest, "decision must be approve or deny", nil, requestID)
	}
	if err != nil {
		return controlErrorWithRequest("approvals.decide.error", "decide_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type: "approvals.decide.response",
		Data: map[string]any{
			wsFieldRequestID: requestID,
			"id":             id,
			"decision":       decision,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
