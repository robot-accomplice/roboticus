package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func TestAnswerRuleProposal_ConfirmWritesBoundAndDeclineLeavesBoundsUntouched(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	repo := db.NewAgencyRuleProposalsRepository(store)

	if _, err := repo.InsertProposal(ctx, db.AgencyRuleProposal{
		ID:          "aabbccdd11112222",
		MessageID:   "m1",
		SessionID:   "s1",
		Quote:       "Never run background checks unasked.",
		ScenarioID:  "background_diagnosis",
		ActionClass: "diagnose",
		Posture:     agency.BoundPostureNever,
		Rationale:   "principal requested never",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.InsertProposal(ctx, db.AgencyRuleProposal{
		ID:          "ddeeff0033334444",
		MessageID:   "m2",
		SessionID:   "s1",
		Quote:       "Do not surface proactive ideas.",
		ScenarioID:  "proactive_ideas",
		ActionClass: agency.ActionClassProposeIdea,
		Posture:     agency.BoundPostureNever,
		Rationale:   "principal requested never",
	}); err != nil {
		t.Fatal(err)
	}

	snap, err := GetAgencyBoundsSnapshot(ctx, store, core.DefaultConfig().Agency)
	if err != nil || len(snap.RuleProposals) != 2 {
		t.Fatalf("expected 2 pending rule proposals in snapshot, got %+v err=%v", snap, err)
	}

	// Decline leaves agency_bounds empty.
	msg, err := AnswerRuleProposal(ctx, store, "ddeeff00", false, "keep ideas on")
	if err != nil || !strings.Contains(msg, "Declined") {
		t.Fatalf("decline failed: msg=%q err=%v", msg, err)
	}
	bounds, err := db.NewAgencyBoundsRepository(store).ListBounds(ctx)
	if err != nil || len(bounds) != 0 {
		t.Fatalf("declined proposal must not write bounds: %+v err=%v", bounds, err)
	}

	// Confirm writes agency_bounds with source="conversation" and tightens policy.
	msg, err = AnswerRuleProposal(ctx, store, "aabbccdd", true, "")
	if err != nil || !strings.Contains(msg, "Confirmed rule") {
		t.Fatalf("confirm failed: msg=%q err=%v", msg, err)
	}
	bounds, err = db.NewAgencyBoundsRepository(store).ListBounds(ctx)
	if err != nil || len(bounds) != 1 {
		t.Fatalf("expected 1 confirmed bound, got %+v err=%v", bounds, err)
	}
	if bounds[0].ScenarioID != "background_diagnosis" || bounds[0].Posture != agency.BoundPostureNever || bounds[0].Source != agency.BoundSourceConversation {
		t.Fatalf("unexpected confirmed bound: %+v", bounds[0])
	}
}
