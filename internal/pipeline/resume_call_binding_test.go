package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/agent"
	"roboticus/internal/db"
)

// TestSeedResumeCall_CarriesTheApprovedInputByteForByte pins the binding between what the operator
// approved and what runs on resume (KOP-376).
//
// The operator approves the tool_input stored on the approval row. The resumed call must run
// exactly those bytes. Any re-encode between the row and the call can change what runs: Go's
// encoding/json escapes <, > and & as <, turns a large integer into a float, sorts map keys
// and keeps only the LAST of two case-colliding keys. A tool that reads the re-encoded form could
// then act on arguments the operator never saw. The stored input below holds each of those forms,
// so any decode-and-re-encode step fails this test.
func TestSeedResumeCall_CarriesTheApprovedInputByteForByte(t *testing.T) {
	store, err := db.Open(t.TempDir() + "/resume.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	const approvalID = "sess-1:0123456789abcdef0123456789abcdef"
	const approvedInput = `{ "to":"ops@example.com" , "Body":"<b>a & b</b>", "body":"x",` +
		` "amount":12345678901234567890, "note":"é" }`
	if err := db.NewApprovalsRepository(store).Create(ctx, db.ApprovalRow{
		ID: approvalID, ToolName: "send_email", ToolInput: approvedInput, SessionID: "sess-1",
		TimeoutAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("create approval row: %v", err)
	}

	p := &Pipeline{store: store}
	sess := NewSession("sess-1", "agent-1", "Bot")
	if err := p.seedResumeCall(ctx, sess, approvalID); err != nil {
		t.Fatalf("seedResumeCall: %v", err)
	}

	msgs := sess.Messages()
	if len(msgs) != 1 || len(msgs[0].ToolCalls) != 1 {
		t.Fatalf("seeded messages = %+v, want one assistant message with one tool call", msgs)
	}
	call := msgs[0].ToolCalls[0]
	if call.Function.Arguments != approvedInput {
		t.Errorf("resumed call arguments differ from the approved input:\n got  %q\n want %q",
			call.Function.Arguments, approvedInput)
	}
	if call.Function.Name != "send_email" {
		t.Errorf("resumed call tool = %q, want send_email", call.Function.Name)
	}
	// The id carries the approval id back to resolveAsyncApprovalID, which is how the resumed turn
	// finds the operator's decision instead of asking again.
	if want := agent.ResumeToolCallIDPrefix + approvalID; call.ID != want {
		t.Errorf("resumed call id = %q, want %q", call.ID, want)
	}
}
