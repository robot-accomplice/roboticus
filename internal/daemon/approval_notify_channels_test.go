package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/agent/policy"
)

// EMAIL NEVER APPROVES (KOP-310). An operator who asked by email is asked on the channels that can
// decide, with buttons there. Their mailbox gets a notice that offers no answer, so no reply to it
// can look like one.
func TestApprovalNotifier_AnEmailRequestIsAskedWhereItCanBeDecided(t *testing.T) {
	r := newFakeRouter("email", "slack")
	n := approvalNotifier{router: r, operatorIDs: []string{"email:jon@example.com", "slack:U1"}}

	n.notify(policy.ApprovalRequest{ID: "ap-1", ToolName: "send_email",
		RequesterPlatform: "email", RequesterSenderID: "jon@example.com"})

	if len(r.sent) != 2 {
		t.Fatalf("sent = %+v, want a question on slack and a notice by email", r.sent)
	}
	for _, msg := range r.sent {
		text := rawNoticeText(t, msg)
		switch msg.Platform {
		case "slack":
			if msg.ApprovalButtonsFor != "ap-1" {
				t.Errorf("the slack question has no buttons for ap-1: %+v", msg)
			}
		case "email":
			if msg.ApprovalButtonsFor != "" || strings.Contains(text, "Reply yes") {
				t.Errorf("the email offers an answer: %q", text)
			}
			if !strings.Contains(text, "slack") {
				t.Errorf("the email does not say where the question was asked: %q", text)
			}
		}
	}
}

// The operator's own chat on a channel that can decide gets the question with its buttons.
func TestApprovalNotifier_TheQuestionInTheOperatorsChatHasButtons(t *testing.T) {
	r := newFakeRouter("telegram")
	n := approvalNotifier{router: r, operatorIDs: []string{"telegram:777"}}
	n.notify(policy.ApprovalRequest{ID: "ap-2", ToolName: "send_email",
		RequesterPlatform: "telegram", RequesterSenderID: "777"})
	if len(r.sent) != 1 || r.sent[0].ApprovalButtonsFor != "ap-2" {
		t.Fatalf("sent = %+v, want one question with buttons for ap-2", r.sent)
	}
}

// When only email can be reached, nobody can decide. The gate must hear that now, not after the
// request runs out its timeout in silence (the 2026-11-23 defect).
func TestApprovalNotifier_EmailAloneReachesNobodyWhoCanDecide(t *testing.T) {
	r := newFakeRouter("email", "telegram")
	n := approvalNotifier{router: r, operatorIDs: []string{"email:jon@example.com"}}
	err := n.CanReachOperator(policy.Requester{Platform: "telegram", SenderID: "666"})
	if err == nil || !strings.Contains(err.Error(), "email cannot") {
		t.Fatalf("CanReachOperator = %v, want a refusal that names email", err)
	}
}
