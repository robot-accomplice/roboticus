// Code organization: dashboard WebSocket control handlers for the memory review queue
// (dreaming plan Phase 2 gate before Phase 3), split from ws_control_dispatch.go.
package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"roboticus/internal/pipeline"
)

const reviewDecidedByDashboard = "operator_dashboard"

// handleMemoryReviewListControl returns held outside-source memory candidates for the dashboard
// Memory -> Review Queue tab. Defaults to pending candidates when status is omitted.
func handleMemoryReviewListControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	if deps.Store == nil {
		return controlErrorWithRequest("memory.review.list.error", wsErrStoreUnavailable, wsMsgMemoryStoreUnavailable, nil, requestID)
	}
	status := strings.TrimSpace(stringFromPatch(cmd.Patch, "status"))
	if status == "" {
		status = "pending"
	}
	candidates, err := pipeline.ListMemoryReviewCandidates(ctx, deps.Store, status)
	if err != nil {
		return controlErrorWithRequest("memory.review.list.error", wsErrListFailed, err.Error(), nil, requestID)
	}
	pendingCount := 0
	if strings.EqualFold(status, "pending") {
		pendingCount = len(candidates)
	} else if pending, perr := pipeline.ListMemoryReviewCandidates(ctx, deps.Store, "pending"); perr == nil {
		pendingCount = len(pending)
	}
	return ServerMessage{
		Type: "memory.review.list.response",
		Data: map[string]any{
			wsFieldRequestID: requestID,
			"status":         status,
			"candidates":     candidates,
			"pending_count":  pendingCount,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleMemoryReviewApproveControl approves a pending held memory candidate and promotes it into
// permanent memory via the canonical pipeline/memory write path.
func handleMemoryReviewApproveControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	if deps.Store == nil {
		return controlErrorWithRequest(wsEvtMemoryReviewApproveError, wsErrStoreUnavailable, wsMsgMemoryStoreUnavailable, nil, requestID)
	}
	id := strings.TrimSpace(stringFromPatch(cmd.Patch, "id"))
	if id == "" {
		return controlErrorWithRequest(wsEvtMemoryReviewApproveError, wsErrInvalidRequest, "candidate id is required", nil, requestID)
	}
	if err := pipeline.ApproveMemoryReviewCandidate(ctx, deps.Store, id, reviewDecidedByDashboard); err != nil {
		code := "approve_failed"
		if errors.Is(err, pipeline.ErrMemoryReviewNotPending) {
			code = "not_pending"
		}
		return controlErrorWithRequest(wsEvtMemoryReviewApproveError, code, err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "memory.review.approve.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "id": id, "status": "approved"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleMemoryReviewRejectControl rejects a pending held memory candidate without promoting it.
func handleMemoryReviewRejectControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, wsFieldRequestID)
	if deps.Store == nil {
		return controlErrorWithRequest(wsEvtMemoryReviewRejectError, wsErrStoreUnavailable, wsMsgMemoryStoreUnavailable, nil, requestID)
	}
	id := strings.TrimSpace(stringFromPatch(cmd.Patch, "id"))
	if id == "" {
		return controlErrorWithRequest(wsEvtMemoryReviewRejectError, wsErrInvalidRequest, "candidate id is required", nil, requestID)
	}
	reason := strings.TrimSpace(stringFromPatch(cmd.Patch, "reason"))
	if err := pipeline.RejectMemoryReviewCandidate(ctx, deps.Store, id, reviewDecidedByDashboard, reason); err != nil {
		code := "reject_failed"
		if errors.Is(err, pipeline.ErrMemoryReviewNotPending) {
			code = "not_pending"
		}
		return controlErrorWithRequest(wsEvtMemoryReviewRejectError, code, err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "memory.review.reject.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "id": id, "status": "rejected"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
