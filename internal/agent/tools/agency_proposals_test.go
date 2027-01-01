package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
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

func TestDecideRuleProposalTool_PlainEnglishConfirmDeclineAndAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ruleRepo := db.NewAgencyRuleProposalsRepository(store)

	if _, err := ruleRepo.InsertProposal(ctx, db.AgencyRuleProposal{
		ID:          "rule-aaa-111",
		MessageID:   "m1",
		SessionID:   "s1",
		Quote:       "Never run background checks unasked",
		ScenarioID:  "background_diagnosis",
		ActionClass: "diagnose",
		Posture:     "never",
		Rationale:   "Operator forbade background checks",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ruleRepo.InsertProposal(ctx, db.AgencyRuleProposal{
		ID:          "rule-bbb-222",
		MessageID:   "m2",
		SessionID:   "s1",
		Quote:       "Ask before rebooking cancelled dinners",
		ScenarioID:  "booking_cancelled",
		ActionClass: "queue_scheduler_job",
		Posture:     "confirm",
		Rationale:   "Operator wants confirmation before booking",
	}); err != nil {
		t.Fatal(err)
	}

	tool := NewDecideRuleProposalTool(store)

	// Non-operator must be refused.
	if _, err := tool.Execute(ctx, `{"decision":"confirmed"}`, &Context{Authority: core.AuthorityPeer}); err == nil {
		t.Fatal("expected non-operator to be refused")
	}

	// Operator can decline by topic_hint with no ID.
	res, err := tool.Execute(ctx, `{"decision":"declined","topic_hint":"dinners"}`, &Context{Authority: core.AuthorityOperator})
	if err != nil || res == nil || !strings.Contains(res.Output, "Cancelled reservation or meeting") {
		t.Fatalf("decline by topic_hint failed: res=%+v err=%v", res, err)
	}

	// Operator can confirm the remaining pending proposal with neither ID nor hint.
	res, err = tool.Execute(ctx, `{"decision":"confirmed"}`, &Context{Authority: core.AuthorityOperator})
	if err != nil || res == nil || !strings.Contains(res.Output, "Read-only status checks and summaries") {
		t.Fatalf("confirm without ID failed: res=%+v err=%v", res, err)
	}

	// Confirming must persist the bound to agency_bounds.
	bounds, err := db.NewAgencyBoundsRepository(store).ListBounds(ctx)
	if err != nil || len(bounds) != 1 || bounds[0].ScenarioID != "background_diagnosis" || bounds[0].Posture != "never" {
		t.Fatalf("expected persisted bound for background_diagnosis=never, got %+v err=%v", bounds, err)
	}

	pending, err := ruleRepo.PendingProposals(ctx, 10)
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending rule proposals remaining, got %d err=%v", len(pending), err)
	}
}

func TestDecideGrantRequestTool_PlainEnglishGrantAndAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	repo := db.NewAgencyRepository(store)

	if _, err := repo.InsertGrantRequest(ctx, "diagnose", 9, 1); err != nil {
		t.Fatal(err)
	}

	tool := NewDecideGrantRequestTool(store)
	if _, err := tool.Execute(ctx, `{"decision":"granted"}`, &Context{Authority: core.AuthorityPeer}); err == nil {
		t.Fatal("expected non-operator to be refused")
	}

	res, err := tool.Execute(ctx, `{"decision":"granted"}`, &Context{Authority: core.AuthorityOperator})
	if err != nil || res == nil || !strings.Contains(res.Output, "read-only status checks and summaries") {
		t.Fatalf("grant without ID failed: res=%+v err=%v", res, err)
	}
	pending, err := repo.PendingGrantRequests(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("expected 0 pending grant requests remaining, got %d err=%v", len(pending), err)
	}
}
