package db

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

// TestCronRepository_FindEquivalentJob verifies the idempotency lookup: a job is
// matched by its natural key (name+schedule+agent) and a different key is not —
// this is what makes a re-POSTed cron job return the existing one instead of
// creating a duplicate.
func TestCronRepository_FindEquivalentJob(t *testing.T) {
	store := testTempStore(t)
	repo := NewCronRepository(store)
	ctx := context.Background()

	if err := repo.CreateJob(ctx, "job-x", "nightly", "desc", "cron", "0 0 * * *", nil, "agent-1", `{}`, "none", "", "", core.AuthorityOperator); err != nil {
		t.Fatalf("CreateJob: %v", err)
	}

	// Same natural key → found, returns the existing id.
	id, found, err := repo.FindEquivalentJob(ctx, "nightly", "cron", "0 0 * * *", "agent-1")
	if err != nil {
		t.Fatalf("FindEquivalentJob: %v", err)
	}
	if !found || id != "job-x" {
		t.Errorf("equivalent lookup = (%q, %v), want (job-x, true)", id, found)
	}

	// Different schedule → not found (would be a genuinely new job).
	if _, found, err := repo.FindEquivalentJob(ctx, "nightly", "cron", "0 1 * * *", "agent-1"); err != nil || found {
		t.Errorf("different-schedule lookup found=%v err=%v, want not found", found, err)
	}
	// Different agent → not found.
	if _, found, err := repo.FindEquivalentJob(ctx, "nightly", "cron", "0 0 * * *", "agent-2"); err != nil || found {
		t.Errorf("different-agent lookup found=%v err=%v, want not found", found, err)
	}
}
