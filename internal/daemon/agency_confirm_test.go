package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/testutil"
)

func confirmFixture(t *testing.T, autonomy string) (*Daemon, *db.Store) {
	t.Helper()
	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.AgencyLevel = core.AgencyLevelBalanced
	cfg.Agency.AutonomyLevel = autonomy
	return &Daemon{cfg: &cfg, store: store}, store
}

func recordPending(t *testing.T, store *db.Store, cfg core.AgencyConfig, class string) string {
	t.Helper()
	id, err := db.NewAgencyRepository(store).RecordDecision(context.Background(), core.AgencyDecision{
		CandidateID: "c-" + db.NewID(), Summary: "Inspect failed job", Scope: "scheduler", ActionClass: class,
		Disposition: agency.DispositionRequiresConfirmation, Reason: "autonomy level requires confirmation",
		EvidenceRefs: []string{"cron_job:1"},
	}, cfg, db.OutcomePendingConfirmation)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A decline is recorded once, and a second answer to the same decision is refused.
func TestAnswerAgencyDecision_DeclineRecordedOnce(t *testing.T) {
	d, store := confirmFixture(t, core.AutonomyLevelAlwaysAsk)
	id := recordPending(t, store, d.cfg.Agency, "diagnose")
	if _, err := d.answerAgencyDecision(context.Background(), id[:8], false, "not now"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.answerAgencyDecision(context.Background(), id, true, ""); err == nil {
		t.Fatal("a second answer to one decision was accepted")
	}
	answers, err := db.NewAgencyRepository(store).AnswersSince(context.Background(), time.Now().Add(-time.Hour))
	if err != nil || len(answers) != 1 || answers[0].Declined != 1 || answers[0].Confirmed != 0 {
		t.Fatalf("answers = %+v err=%v, want one decline", answers, err)
	}
}

// A confirmation does not run a task that the policy now blocks; the refusal is recorded.
func TestAnswerAgencyDecision_ConfirmRefusedWhenPolicyNowBlocks(t *testing.T) {
	d, store := confirmFixture(t, core.AutonomyLevelAlwaysAsk)
	id := recordPending(t, store, d.cfg.Agency, "diagnose")
	d.cfg.Agency.Paused = true
	text, err := d.answerAgencyDecision(context.Background(), id, true, "")
	if err != nil || !strings.Contains(text, "not run") {
		t.Fatalf("text=%q err=%v, want a refusal", text, err)
	}
	rec, err := db.NewAgencyRepository(store).DecisionByID(context.Background(), id)
	if err != nil || rec.Outcome != agencyConfirmRefusedOutcome {
		t.Fatalf("outcome = %q err=%v, want %q", rec.Outcome, err, agencyConfirmRefusedOutcome)
	}
}

// Enough confirmations make the agent ask once; granting writes the bound that lets the class
// run alone; revoking takes it back.
func TestEarnedAutonomy_RequestGrantRevoke(t *testing.T) {
	d, store := confirmFixture(t, core.AutonomyLevelAlwaysAsk)
	d.cfg.Agency.EarnedAutonomy = core.AgencyEarnedAutonomyConfig{Enabled: true, MinDecisions: 3, MinAcceptanceRate: 0.9, WindowDays: 30}
	ctx := context.Background()
	repo := db.NewAgencyRepository(store)
	for i := 0; i < 3; i++ {
		if err := repo.SetConfirmation(ctx, recordPending(t, store, d.cfg.Agency, "diagnose"), db.ConfirmationConfirmed, ""); err != nil {
			t.Fatal(err)
		}
	}
	d.requestAgencyGrants(ctx, time.Now())
	d.requestAgencyGrants(ctx, time.Now())
	reqs, err := repo.PendingGrantRequests(ctx)
	if err != nil || len(reqs) != 1 || reqs[0].ActionClass != "diagnose" {
		t.Fatalf("requests = %+v err=%v, want one for diagnose", reqs, err)
	}
	if _, err := pipeline.AnswerGrantRequest(ctx, store, reqs[0].ID[:8], true, ""); err != nil {
		t.Fatal(err)
	}
	bounds, _ := db.NewAgencyBoundsRepository(store).ListBounds(ctx)
	pol := agency.NewPolicy(d.cfg.Agency)
	cand := agency.CandidateAction{ID: "c", Summary: "s", Scope: "scheduler", ActionClass: "diagnose", EvidenceRefs: []string{"e"}}
	if got := pol.ClassifyWithBounds(cand, bounds).Disposition; got != agency.DispositionExecuteAllowed {
		t.Fatalf("after the grant diagnose = %q, want execute_allowed", got)
	}
	if err := pipeline.RevokeGrant(ctx, store, "diagnose", "test"); err != nil {
		t.Fatal(err)
	}
	bounds, _ = db.NewAgencyBoundsRepository(store).ListBounds(ctx)
	if got := pol.ClassifyWithBounds(cand, bounds).Disposition; got != agency.DispositionRequiresConfirmation {
		t.Fatalf("after the revoke diagnose = %q, want requires_confirmation", got)
	}
	d.requestAgencyGrants(ctx, time.Now())
	if reqs, _ := repo.PendingGrantRequests(ctx); len(reqs) != 0 {
		t.Fatal("the agent asked again right after a revoke")
	}
}

// A denial writes no bound.
func TestEarnedAutonomy_DenyWritesNoBound(t *testing.T) {
	_, store := confirmFixture(t, core.AutonomyLevelAlwaysAsk)
	ctx := context.Background()
	id, err := db.NewAgencyRepository(store).InsertGrantRequest(ctx, "diagnose", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pipeline.AnswerGrantRequest(ctx, store, id, false, "no"); err != nil {
		t.Fatal(err)
	}
	if bounds, _ := db.NewAgencyBoundsRepository(store).ListBounds(ctx); len(bounds) != 0 {
		t.Fatalf("a denial wrote bounds: %+v", bounds)
	}
	if _, err := pipeline.AnswerGrantRequest(ctx, store, id, true, ""); err == nil {
		t.Fatal("a denied request was granted later")
	}
}
