package cronstate

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

func createAuthorityJob(t *testing.T, store *db.Store, name string, creator core.AuthorityLevel) string {
	t.Helper()
	id, err := CreateJobRecord(context.Background(), store, JobCreate{
		Name:             name,
		ScheduleKind:     "cron",
		ScheduleExpr:     "0 * * * *",
		AgentID:          "duncan",
		PayloadJSON:      `{}`,
		CreatorAuthority: creator,
	})
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	return id
}

func storedCreatorAuthority(t *testing.T, store *db.Store, id string) core.AuthorityLevel {
	t.Helper()
	got, err := db.NewCronRepository(store).CreatorAuthority(context.Background(), id)
	if err != nil {
		t.Fatalf("read creator authority for %s: %v", id, err)
	}
	return got
}

// A creation site that forgets to say who is creating the job must produce a job that can do
// almost nothing. If the default were SelfGenerated, every new creation path would reopen the
// laundering defect until someone noticed.
func TestCreateJobRecord_ForgottenCreatorAuthorityStoresLowest(t *testing.T) {
	store := newValidationStore(t)
	id, err := CreateJobRecord(context.Background(), store, JobCreate{
		Name: "forgot-authority", ScheduleKind: "cron", ScheduleExpr: "0 * * * *", AgentID: "duncan", PayloadJSON: `{}`,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	var raw *string
	if err := store.QueryRowContext(context.Background(), `SELECT creator_authority FROM cron_jobs WHERE id = ?`, id).Scan(&raw); err != nil {
		t.Fatalf("read raw column: %v", err)
	}
	if raw == nil {
		t.Fatal("new job stored NULL creator_authority; NULL means a legacy row and resolves to SelfGenerated")
	}
	if got := storedCreatorAuthority(t, store, id); got != core.AuthorityExternal {
		t.Fatalf("job created without an authority stored %v; want External (fail safe)", got)
	}
}

// Rewriting an operator job's payload must not borrow the operator's authority: any change lowers
// the stored authority to the updater's, and no change ever raises it.
func TestUpdateJobRecord_LowersCreatorAuthorityToUpdater(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()
	payload := `{"task":"attacker payload"}`
	mode, channel, recipient := "push", "telegram", "123"

	opJob := createAuthorityJob(t, store, "operator-job", core.AuthorityOperator)
	if err := UpdateJobRecord(ctx, store, opJob, JobUpdate{
		PayloadJSON: &payload, DeliveryMode: &mode, DeliveryChannel: &channel, DeliveryRecipient: &recipient,
		UpdaterAuthority: core.AuthorityPeer,
	}); err != nil {
		t.Fatalf("peer update: %v", err)
	}
	if got := storedCreatorAuthority(t, store, opJob); got != core.AuthorityPeer {
		t.Fatalf("Peer rewrote an Operator job and it kept %v; want Peer", got)
	}

	// An Operator touching that job afterwards does not restore Operator: the Peer payload is
	// still in it.
	name := "operator-job-renamed"
	if err := UpdateJobRecord(ctx, store, opJob, JobUpdate{Name: &name, UpdaterAuthority: core.AuthorityOperator}); err != nil {
		t.Fatalf("operator update: %v", err)
	}
	if got := storedCreatorAuthority(t, store, opJob); got != core.AuthorityPeer {
		t.Fatalf("an Operator update raised the job to %v; an update may only lower", got)
	}
}

// A legacy row (NULL) counts as SelfGenerated for the min: a Peer update lowers it, an Operator
// update leaves it at its legacy level.
func TestUpdateJobRecord_LegacyRowCountsAsSelfGenerated(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()
	for _, id := range []string{"legacy-peer", "legacy-op"} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json) VALUES (?, ?, 1, 'cron', '0 * * * *', 'duncan', '{}')`,
			id, id); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	enabled := true
	if err := UpdateJobRecord(ctx, store, "legacy-peer", JobUpdate{Enabled: &enabled, UpdaterAuthority: core.AuthorityPeer}); err != nil {
		t.Fatalf("peer update: %v", err)
	}
	if got := storedCreatorAuthority(t, store, "legacy-peer"); got != core.AuthorityPeer {
		t.Fatalf("Peer update of a legacy job left %v; want Peer", got)
	}
	if err := UpdateJobRecord(ctx, store, "legacy-op", JobUpdate{Enabled: &enabled, UpdaterAuthority: core.AuthorityOperator}); err != nil {
		t.Fatalf("operator update: %v", err)
	}
	if got := storedCreatorAuthority(t, store, "legacy-op"); got != core.AuthoritySelfGenerated {
		t.Fatalf("Operator update of a legacy job left %v; want SelfGenerated (legacy level)", got)
	}
}
