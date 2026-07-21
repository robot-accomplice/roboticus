package db

import (
	"context"
	"testing"
	"time"
)

// An approval must record WHO asked for it, not only who approved it.
//
// approval_requests carried decided_by (the approver) and never the requester. So when the reconciler
// resumed an approved turn, it had row.SessionID and nothing else identifying the sender:
//
//	outcome, err := pipeline.RunPipeline(ctx, d.pipe, cfg, pipeline.Input{
//	    SessionID: row.SessionID, AgentID: ..., Platform: platform, ChatID: chatID,
//	    ResumeApprovalID: row.ID,
//	})   // <- no Claim
//
// With no Claim, ResolveSecurityClaim(AuthorityChannel, nil) returns AuthorityExternal/anonymous
// (internal/pipeline/config.go). This is NOT a privilege escalation -- stageAuthority's only mutation
// is the threat-caution DOWNGRADE and there is no elevation path, so External is the floor and stays
// there. It is the opposite: an operator-APPROVED action resumes with anonymous authority, the tool it
// was approved for is refused, and per the at-most-once contract the claim is not released -- so the
// row stays claimed and the work is stranded rather than retried.
//
// The resume is a CONTINUATION of the original turn, so it must carry the original requester's
// authority. That was unreconstructible: sessions persist no authority or claim, and scope_key is only
// platform:chatID -- for a group chat the chat is not the sender. Recording the requester at creation
// is the only honest source, which is what this adds.
func TestApprovals_RecordsTheRequesterNotOnlyTheApprover(t *testing.T) {
	store := openTestStore(t)
	repo := NewApprovalsRepository(store)
	ctx := context.Background()

	err := repo.Create(ctx, ApprovalRow{
		ID:                "a1",
		ToolName:          "browser_type",
		ToolInput:         `{"ref":"e1"}`,
		SessionID:         "s1",
		RequesterSenderID: "sender-42",
		RequesterPlatform: "telegram",

		TimeoutAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	row, err := repo.Get(ctx, "a1")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if row.RequesterSenderID != "sender-42" {
		t.Errorf("RequesterSenderID = %q, want %q: without it the resume cannot rebuild the claim and "+
			"runs anonymous, so the approved tool is refused and the turn strands", row.RequesterSenderID, "sender-42")
	}
	if row.RequesterPlatform != "telegram" {
		t.Errorf("requester scope lost: platform=%q", row.RequesterPlatform)
	}
}

// A pre-existing row (created before this column) must still read, with empty requester fields rather
// than a scan error. An approval outliving a migration is normal -- they sit pending by design.
func TestApprovals_RowsPredatingTheRequesterColumnStillRead(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	// Write the OLD shape directly: no requester columns.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO approval_requests (id, tool_name, tool_input, session_id, status, timeout_at)
		 VALUES ('old1','t','{}','s1','pending',?)`,
		time.Now().Add(time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}

	row, err := NewApprovalsRepository(store).Get(ctx, "old1")
	if err != nil {
		t.Fatalf("a row predating the requester column must still read, got: %v", err)
	}
	if row.RequesterSenderID != "" {
		t.Errorf("a legacy row invented a requester: %q", row.RequesterSenderID)
	}
	// And that empty requester must NOT be mistaken for a real one: the resume treats it as unknown and
	// falls back, rather than building a claim for sender "".
}
