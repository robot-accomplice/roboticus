package tools

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/testutil"
)

func TestDecideProposalTool_PlainEnglishNoIDNoReasonAndAuthorityCheck(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	inspRepo := db.NewInspirationRepository(store)

	if _, err := inspRepo.InsertIdea(ctx, db.InspirationIdeaRow{
		ID:           "1111aaaa2222bbbb",
		Title:        "Check flight reminder",
		Rationale:    "Old flight reminder in working memory",
		NextStep:     "Ask about airport arrival",
		EvidenceRefs: []string{"working_memory:w1"},
		DedupHash:    "hash-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := inspRepo.InsertIdea(ctx, db.InspirationIdeaRow{
		ID:           "3333cccc4444dddd",
		Title:        "Verify email integration",
		Rationale:    "Earlier SMTP failure",
		NextStep:     "Test SMTP",
		EvidenceRefs: []string{"episodic_memory:e1"},
		DedupHash:    "hash-2",
	}); err != nil {
		t.Fatal(err)
	}

	tool := NewDecideProposalTool(store)

	// Non-operator must be refused.
	if _, err := tool.Execute(ctx, `{"decision":"rejected"}`, &Context{Authority: core.AuthorityPeer}); err == nil {
		t.Fatal("expected non-operator to be refused")
	}

	// Operator can reject by title_hint with no ID and no reason.
	res, err := tool.Execute(ctx, `{"decision":"rejected","title_hint":"flight"}`, &Context{Authority: core.AuthorityOperator})
	if err != nil || res == nil || !strings.Contains(res.Output, "Check flight reminder") {
		t.Fatalf("reject by title_hint failed: res=%+v err=%v", res, err)
	}

	// Operator can accept the remaining pending proposal with neither ID, hint, nor reason.
	res, err = tool.Execute(ctx, `{"decision":"accepted"}`, &Context{Authority: core.AuthorityOperator})
	if err != nil || res == nil || !strings.Contains(res.Output, "Verify email integration") {
		t.Fatalf("accept without ID/reason failed: res=%+v err=%v", res, err)
	}

	pending, err := inspRepo.PendingInspirationIdeas(ctx, 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending proposals remaining, got %d err=%v", len(pending), err)
	}
}
