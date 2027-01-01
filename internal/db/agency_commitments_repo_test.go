package db

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/core"
)

func TestAgencyCommitmentRepository_LifecycleAndInitiativeEvents(t *testing.T) {
	store := openTestStore(t)
	repo := NewAgencyCommitmentRepository(store)
	ctx := context.Background()

	if err := repo.Upsert(ctx, core.AgencyCommitmentRow{
		ID:               "cmt_1",
		Title:            "Confirm Q1 hardware shipment",
		Kind:             "waiting_on",
		Status:           "waiting_on",
		Owner:            "vendor@example.com",
		Priority:         0.9,
		VerificationHint: "check shipping confirmation email",
		SourceRef:        "mail:123",
	}); err != nil {
		t.Fatalf("Upsert active commitment: %v", err)
	}
	if err := repo.Upsert(ctx, core.AgencyCommitmentRow{
		ID:       "cmt_done",
		Title:    "Already finished item",
		Kind:     "user_goal",
		Status:   "resolved",
		Priority: 1.0,
	}); err != nil {
		t.Fatalf("Upsert resolved commitment: %v", err)
	}

	active, err := repo.ActiveDue(ctx, 10)
	if err != nil {
		t.Fatalf("ActiveDue: %v", err)
	}
	if len(active) != 1 || active[0].ID != "cmt_1" {
		t.Fatalf("expected only cmt_1 in ActiveDue, got %#v", active)
	}

	if err := repo.MarkChecked(ctx, "cmt_1", time.Now().UTC()); err != nil {
		t.Fatalf("MarkChecked: %v", err)
	}
	if err := repo.RecordInitiativeEvent(ctx, core.AgencyInitiativeEvent{
		TriggerSource:    "mail_arrival",
		CommitmentID:     "cmt_1",
		ActionClass:      "prepare_brief",
		ValueScore:       0.85,
		UrgencyScore:     0.7,
		InterruptionCost: 0.2,
		NetScore:         0.395,
		Channel:          "telegram",
		Outcome:          "surfaced",
	}); err != nil {
		t.Fatalf("RecordInitiativeEvent: %v", err)
	}

	if err := repo.UpdateStatus(ctx, "cmt_1", "resolved"); err != nil {
		t.Fatalf("UpdateStatus: %v", err)
	}
	after, err := repo.ActiveDue(ctx, 10)
	if err != nil {
		t.Fatalf("ActiveDue after resolve: %v", err)
	}
	if len(after) != 0 {
		t.Fatalf("resolved commitment must no longer appear in ActiveDue, got %#v", after)
	}
}
