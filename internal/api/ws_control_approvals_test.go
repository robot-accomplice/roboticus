package api

import (
	"context"
	"encoding/json"
	"testing"

	"roboticus/internal/agent/policy"
)

func TestWSControlApprovalsDecide(t *testing.T) {
	mgr := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"send_email"},
	})
	req := mgr.RequestApproval("ap-1", "send_email", `{"to":"bob@example.com"}`, "sess-1", "turn-1", policy.Requester{})

	payload, _ := json.Marshal(ControlCommand{
		Command: controlApprovalDecide,
		Patch: map[string]any{
			"request_id": "req-1",
			"id":         req.ID,
			"decision":   "approve",
		},
	})
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Approvals: mgr}, payload)
	if msg.Type != "approvals.decide.response" {
		t.Fatalf("want approvals.decide.response, got %q (%+v)", msg.Type, msg.Data)
	}
	if got := mgr.Status(req.ID); got != policy.ApprovalApproved {
		t.Fatalf("want ApprovalApproved, got %q", got)
	}

	req2 := mgr.RequestApproval("ap-2", "send_email", `{"to":"alice@example.com"}`, "sess-2", "turn-2", policy.Requester{})
	denyPayload, _ := json.Marshal(ControlCommand{
		Command: controlApprovalDecide,
		Patch: map[string]any{
			"request_id": "req-2",
			"id":         req2.ID,
			"decision":   "deny",
			"reason":     "not now",
		},
	})
	denyMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{Approvals: mgr}, denyPayload)
	if denyMsg.Type != "approvals.decide.response" {
		t.Fatalf("want approvals.decide.response on deny, got %q (%+v)", denyMsg.Type, denyMsg.Data)
	}
	if got := mgr.Status(req2.ID); got != policy.ApprovalDenied {
		t.Fatalf("want ApprovalDenied, got %q", got)
	}

	// Nil approval manager must fail closed with error response.
	nilMsg := handleWebSocketControl(context.Background(), WSHandlerDeps{}, payload)
	if nilMsg.Type != "approvals.decide.error" {
		t.Fatalf("want approvals.decide.error when manager nil, got %q", nilMsg.Type)
	}
}
