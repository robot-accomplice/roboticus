package mechanic

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// The loops domain answers the question wiring's ever/never check passes forever: this ran for
// months and quietly stopped. Everything is enabled, the process is up, no error is logged, and
// the work is simply not happening.

// THE HEARTBEAT. Every successful poll bumps wallet_balances.updated_at, so the table is a record
// of whether the RPC endpoint has actually answered — without asking it. A stale stamp is the
// silent capability loss: the product keeps displaying a number, and the number is simply old.
func TestCheckBalancePollerFreshness_ReportsAPollerThatStoppedProducing(t *testing.T) {
	cfg, store := walletFixture(t, touchWalletFile(t), 60, "https://rpc.example/v1")
	writeBalanceAt(t, store, "USDC", 48*time.Hour)

	d := loopsDomain{cfg: cfg, store: store}
	var report DomainReport
	var a LoopsAnalysis
	d.checkBalancePollerFreshness(context.Background(), &report, &a)

	if len(report.Proposed) != 1 {
		t.Fatalf("balances 48h old on a 60s poll must be reported; got %+v", report.Proposed)
	}
	if a.BalanceAgeSeconds < int((47 * time.Hour).Seconds()) {
		t.Errorf("BalanceAgeSeconds = %d, want roughly 48h so the report carries the measurement", a.BalanceAgeSeconds)
	}
}

// WHY THE THRESHOLD IS A MULTIPLE OF THE OPERATOR'S OWN INTERVAL: a deliberately slow poll is a
// choice, not a fault. A fixed duration would report a correctly-working hourly poll as broken.
func TestCheckBalancePollerFreshness_RespectsTheConfiguredInterval(t *testing.T) {
	// 2h old. On a 60s poll that is far past the window; on a 6h poll it is one interval.
	for _, tc := range []struct {
		pollSeconds int
		wantFinding bool
	}{
		{pollSeconds: 60, wantFinding: true},
		{pollSeconds: 6 * 3600, wantFinding: false},
	} {
		cfg, store := walletFixture(t, touchWalletFile(t), tc.pollSeconds, "https://rpc.example/v1")
		writeBalanceAt(t, store, "USDC", 2*time.Hour)
		d := loopsDomain{cfg: cfg, store: store}
		var report DomainReport
		var a LoopsAnalysis
		d.checkBalancePollerFreshness(context.Background(), &report, &a)
		if got := len(report.Proposed) > 0; got != tc.wantFinding {
			t.Errorf("poll interval %ds with 2h-old balances: finding=%v, want %v (%+v)",
				tc.pollSeconds, got, tc.wantFinding, report.Proposed)
		}
	}
}

// WHY: a poller switched off is not a poller that failed. Stale balances are then the configured
// outcome, and reporting them would be reporting the operator's own decision back at them.
func TestCheckBalancePollerFreshness_SilentWhenThePollerIsDeliberatelyOff(t *testing.T) {
	for name, cfgFn := range map[string]func() (*core.Config, *db.Store){
		"interval zero": func() (*core.Config, *db.Store) { return walletFixture(t, "", 0, "https://rpc.example/v1") },
		"no rpc url":    func() (*core.Config, *db.Store) { return walletFixture(t, "", 60, "") },
	} {
		cfg, store := cfgFn()
		writeBalanceAt(t, store, "USDC", 100*time.Hour)
		d := loopsDomain{cfg: cfg, store: store}
		var report DomainReport
		var a LoopsAnalysis
		d.checkBalancePollerFreshness(context.Background(), &report, &a)
		if len(report.Proposed) != 0 {
			t.Errorf("%s: a disabled poller must produce no finding; got %+v", name, report.Proposed)
		}
	}
}

// WHY THE MATURITY GATE: "never recorded a balance" is the signal that the poller has never once
// succeeded — but on a young instance it just means "not yet", and a wall of findings on a fresh
// install is how a detector gets ignored.
func TestCheckBalancePollerFreshness_NeverRecordedIsOnlyAFindingOnAMatureInstance(t *testing.T) {
	for _, mature := range []bool{false, true} {
		cfg, store := walletFixture(t, touchWalletFile(t), 60, "https://rpc.example/v1")
		d := loopsDomain{cfg: cfg, store: store}
		var report DomainReport
		a := LoopsAnalysis{Mature: mature}
		d.checkBalancePollerFreshness(context.Background(), &report, &a)
		if got := len(report.Proposed) > 0; got != mature {
			t.Errorf("mature=%v: finding=%v, want %v (%+v)", mature, got, mature, report.Proposed)
		}
	}
}

func loopsFixture(t *testing.T) (*core.Config, *db.Store) {
	t.Helper()
	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	return &cfg, store
}

// matureAnalysis is what every "never happened" check needs before absence means anything.
func matureAnalysis() *LoopsAnalysis { return &LoopsAnalysis{Mature: true} }

func insertCronJob(t *testing.T, store *db.Store, name, mode, channel string, nextRun time.Time, consecutiveErrors int) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, agent_id, payload_json,
		     delivery_mode, delivery_channel, next_run_at, consecutive_errors, last_error)
		 VALUES (?, ?, 1, 'every', 'agent', '{}', ?, ?, ?, ?, ?)`,
		name+"-id", name, mode, channel, db.EpochMs(nextRun), consecutiveErrors, "boom"); err != nil {
		t.Fatalf("insert cron job: %v", err)
	}
}

// WHY: the job runs on schedule, SUCCEEDS, and its output reaches nobody. Every signal an operator
// would look at says healthy — last_status ok, no error, next run scheduled — and the work is
// being discarded. Nothing reports this today.
func TestCheckCronJobs_ReportsDeliveryToAChannelThatIsGone(t *testing.T) {
	cfg, store := loopsFixture(t)
	cfg.Channels.Telegram = nil // telegram is not configured
	future := time.Now().UTC().Add(time.Hour)
	insertCronJob(t, store, "daily-digest", "channel", "telegram", future, 0)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	a := matureAnalysis()
	d.checkCronJobs(context.Background(), &report, a)

	if len(report.Proposed) != 1 {
		t.Fatalf("a job delivering to an unconfigured channel must be reported; got %+v", report.Proposed)
	}
	if !strings.Contains(report.Proposed[0].Summary, "telegram") || !strings.Contains(report.Proposed[0].Summary, "daily-digest") {
		t.Errorf("the finding must name the job and the channel; got %q", report.Proposed[0].Summary)
	}
	if a.OrphanedDeliveries != 1 || a.CronJobsChecked != 1 {
		t.Errorf("analysis = %+v, want 1 orphaned delivery out of 1 job checked", a)
	}
}

// WHY: delivery_mode 'none' means the job was never meant to deliver anywhere. Reporting its empty
// channel would fire on every local-only schedule.
func TestCheckCronJobs_NoDeliveryModeIsNotAnOrphanedDelivery(t *testing.T) {
	cfg, store := loopsFixture(t)
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true}
	future := time.Now().UTC().Add(time.Hour)
	insertCronJob(t, store, "local-job", "none", "", future, 0)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	d.checkCronJobs(context.Background(), &report, matureAnalysis())
	if len(report.Proposed) != 0 {
		t.Fatalf("a job that delivers nowhere by design is not a finding; got %+v", report.Proposed)
	}
}

// WHY: an ENABLED job whose next run is long past is one nothing is executing — a dead scheduler
// loop or a lease no live holder will release. It is indistinguishable from a working schedule
// until someone goes looking for output that never arrived.
func TestCheckCronJobs_ReportsAnOverdueJobNothingIsRunning(t *testing.T) {
	cfg, store := loopsFixture(t)
	past := time.Now().UTC().Add(-6 * time.Hour)
	insertCronJob(t, store, "hourly-sync", "none", "", past, 0)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	a := matureAnalysis()
	d.checkCronJobs(context.Background(), &report, a)

	if len(report.Proposed) != 1 || a.OverdueJobs != 1 {
		t.Fatalf("a job 6h past its due time must be reported; got %+v (%+v)", report.Proposed, a)
	}
}

// WHY THE GRACE WINDOW: a busy or briefly-restarted daemon catches up. Reporting a job a minute
// late would fire constantly on a healthy instance, which is how a detector gets ignored.
func TestCheckCronJobs_ToleratesAJobThatIsMerelyLate(t *testing.T) {
	cfg, store := loopsFixture(t)
	justLate := time.Now().UTC().Add(-2 * time.Minute)
	insertCronJob(t, store, "frequent", "none", "", justLate, 0)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	d.checkCronJobs(context.Background(), &report, matureAnalysis())
	if len(report.Proposed) != 0 {
		t.Fatalf("a job two minutes late is a busy daemon, not a dead one; got %+v", report.Proposed)
	}
}

// WHY: a job failing every single time is not a transient. It fires on schedule forever and
// accomplishes nothing on each run, and the schedule looks healthy from every angle but its results.
func TestCheckCronJobs_ReportsAJobThatFailsEveryTime(t *testing.T) {
	cfg, store := loopsFixture(t)
	future := time.Now().UTC().Add(time.Hour)
	insertCronJob(t, store, "broken", "none", "", future, cronConsecutiveErrorLimit)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	a := matureAnalysis()
	d.checkCronJobs(context.Background(), &report, a)

	if len(report.Proposed) != 1 || a.FailingJobs != 1 {
		t.Fatalf("a job at the consecutive-error limit must be reported; got %+v (%+v)", report.Proposed, a)
	}
	if !strings.Contains(report.Proposed[0].Summary, "boom") {
		t.Errorf("the finding must carry the recorded error so it is actionable; got %q", report.Proposed[0].Summary)
	}
}

func insertAgencyEvaluation(t *testing.T, store *db.Store, id string, candidates int, outcome, errText string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO agency_evaluations (id, candidate_count, outcome, error) VALUES (?, ?, ?, ?)`,
		id, candidates, outcome, errText); err != nil {
		t.Fatalf("insert agency evaluation: %v", err)
	}
}

// WHY THIS IS NOT THE WIRING CHECK: wiring asks whether agency has EVER recorded a decision, and a
// loop that ran for months then stopped finding work passes that forever. This is the case it
// misses — the loop runs, rows are written, and every one of them is empty.
func TestCheckAgencyProductivity_ReportsALoopThatProposesNothing(t *testing.T) {
	cfg, store := loopsFixture(t)
	cfg.Agency.Enabled = true
	for i := 0; i < agencyEvaluationWindow; i++ {
		insertAgencyEvaluation(t, store, fmt.Sprintf("eval-%02d", i), 0, "ok", "")
	}

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	a := matureAnalysis()
	d.checkAgencyProductivity(context.Background(), &report, a)

	if len(report.Proposed) != 1 {
		t.Fatalf("a full window of zero-candidate evaluations must be reported; got %+v", report.Proposed)
	}
	if a.AgencyEvalsChecked != agencyEvaluationWindow {
		t.Errorf("AgencyEvalsChecked = %d, want %d", a.AgencyEvalsChecked, agencyEvaluationWindow)
	}
}

// WHY: one productive evaluation in the window means the loop still finds work. A quiet stretch is
// normal; a loop that has stopped is not, and only a RUN of empty results distinguishes them.
func TestCheckAgencyProductivity_OneProductiveEvaluationClearsIt(t *testing.T) {
	cfg, store := loopsFixture(t)
	cfg.Agency.Enabled = true
	for i := 0; i < agencyEvaluationWindow-1; i++ {
		insertAgencyEvaluation(t, store, fmt.Sprintf("eval-%02d", i), 0, "ok", "")
	}
	insertAgencyEvaluation(t, store, "eval-productive", 3, "ok", "")

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	d.checkAgencyProductivity(context.Background(), &report, matureAnalysis())
	if len(report.Proposed) != 0 {
		t.Fatalf("a loop that found work within the window is producing; got %+v", report.Proposed)
	}
}

// WHY THE WINDOW MUST BE FULL: with only a handful of evaluations recorded, "all empty" is not a
// run — it is a small sample, and reporting it would fire on any instance that recently enabled
// agency.
func TestCheckAgencyProductivity_NeedsAFullWindowBeforeJudging(t *testing.T) {
	cfg, store := loopsFixture(t)
	cfg.Agency.Enabled = true
	for i := 0; i < 3; i++ {
		insertAgencyEvaluation(t, store, fmt.Sprintf("eval-%02d", i), 0, "ok", "")
	}
	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	d.checkAgencyProductivity(context.Background(), &report, matureAnalysis())
	if len(report.Proposed) != 0 {
		t.Fatalf("three evaluations is a sample, not a run; got %+v", report.Proposed)
	}
}

// WHY: a loop that errors every time is a different finding from one that finds nothing, and it
// points somewhere different — read the error, not the providers.
func TestCheckAgencyProductivity_DistinguishesFailingFromUnproductive(t *testing.T) {
	cfg, store := loopsFixture(t)
	cfg.Agency.Enabled = true
	for i := 0; i < agencyEvaluationWindow; i++ {
		insertAgencyEvaluation(t, store, fmt.Sprintf("eval-%02d", i), 0, "error", "provider exploded")
	}
	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	d.checkAgencyProductivity(context.Background(), &report, matureAnalysis())
	if len(report.Proposed) != 1 {
		t.Fatalf("a fully failing window must be reported; got %+v", report.Proposed)
	}
	if !strings.Contains(report.Proposed[0].Summary, "failed") {
		t.Errorf("a failing loop must not be reported as merely unproductive; got %q", report.Proposed[0].Summary)
	}
}

func insertSession(t *testing.T, store *db.Store, id, status string, lastMessageAge time.Duration) {
	t.Helper()
	ctx := context.Background()
	// Epoch ms, because that is what the migrated schema stores (KOP-434). A text
	// timestamp here would keep TEXT affinity and compare the way the pre-migration
	// code expected, hiding the type mismatch this fixture exists to expose.
	created := db.EpochMs(time.Now().UTC().Add(-lastMessageAge))
	if _, err := store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
		 VALUES (?, 'agent', ?, ?, ?, CAST(unixepoch('subsec') * 1000 AS INTEGER))`, id, id, status, created); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, created_at)
		 VALUES (?, ?, 'user', 'hi', ?)`, id+"-msg", id, created); err != nil {
		t.Fatalf("insert message: %v", err)
	}
}

// WHY IT MEASURES MESSAGES, NOT sessions.updated_at: that column is bumped when a session is
// ARCHIVED, not when it is used, so reading it as activity would call a busy session stale and a
// stale one fresh. Hygiene reaps DORMANT EXPIRED sessions, so one that never leaves 'active' is
// never reaped and never reported — it just accumulates.
func TestCheckStuckActiveSessions_ReportsAnActiveSessionNothingHasTouched(t *testing.T) {
	cfg, store := loopsFixture(t)
	insertSession(t, store, "stuck", "active", staleActiveSessionAge+48*time.Hour)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	a := matureAnalysis()
	d.checkStuckActiveSessions(context.Background(), &report, a, false, nil)

	if len(report.Proposed) != 1 || a.StaleActiveSessions != 1 {
		t.Fatalf("an active session with no message for over the window must be reported; got %+v (%+v)", report.Proposed, a)
	}
}

// WHY: an archived session is already on the path hygiene reaps. Reporting it would be reporting
// the system working.
func TestCheckStuckActiveSessions_IgnoresArchivedAndRecentSessions(t *testing.T) {
	cfg, store := loopsFixture(t)
	insertSession(t, store, "archived-old", "archived", staleActiveSessionAge+48*time.Hour)
	insertSession(t, store, "active-recent", "active", time.Hour)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	d.checkStuckActiveSessions(context.Background(), &report, matureAnalysis(), false, nil)
	if len(report.Proposed) != 0 {
		t.Fatalf("an archived session and a live one are both fine; got %+v", report.Proposed)
	}
}

// THE OTHER HALF, and the one a mutation caught missing: a job delivering to a channel that IS
// configured must produce nothing. Without this, a check that reported every delivering job would
// pass the whole suite — the orphan test would still see its finding, and the operator would get a
// warning for every healthy schedule they own.
func TestCheckCronJobs_AConfiguredDeliveryChannelIsNotAFinding(t *testing.T) {
	cfg, store := loopsFixture(t)
	// Enabled:true is what configuredChannelNames requires. NOTE (surfaced to the operator, not
	// silently papered over): the DAEMON's registerTelegram ignores this flag and registers on
	// keystore-token presence alone, so the two disagree about what "configured" means for
	// telegram. Until that is settled this check follows the flag, as every status surface does.
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true}
	future := time.Now().UTC().Add(time.Hour)
	insertCronJob(t, store, "working-digest", "channel", "telegram", future, 0)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	a := matureAnalysis()
	d.checkCronJobs(context.Background(), &report, a)

	if len(report.Proposed) != 0 {
		t.Fatalf("a job delivering to a CONFIGURED channel is healthy; got %+v", report.Proposed)
	}
	if a.OrphanedDeliveries != 0 || a.CronJobsChecked != 1 {
		t.Errorf("analysis = %+v, want the job checked and no orphan", a)
	}
}

func recordGuardViolation(t *testing.T, store *db.Store, turnID, key, violation string) {
	t.Helper()
	details := fmt.Sprintf(`{"%s":[%q]}`, key, violation)
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO turn_diagnostic_events (id, turn_id, seq, event_type, details_json)
		 VALUES (?, ?, 1, 'guard_contract_evaluated', ?)`, turnID+"-ev", turnID, details); err != nil {
		t.Fatalf("insert diagnostic event: %v", err)
	}
}

// WHAT THIS REPORTS AND WHAT IT REFUSES TO CLAIM. A guard that has never fired is EITHER
// unreachable (which has happened in this codebase more than once) OR correctly quiet because the
// shaping upstream works. Recorded state cannot separate them, so the finding is an inventory and
// its own text says so. It is worth having because a guard that fires means shaping already
// failed, making a never-fired guard the shortlist for removal.
func TestCheckSilentGuards_ListsGuardsThatHaveNeverFired(t *testing.T) {
	cfg, store := loopsFixture(t)
	recordGuardViolation(t, store, "turn-1", "violations", "north_star: answer drifted")

	d := loopsDomain{cfg: cfg, store: store, guardNames: []string{"north_star", "truthfulness", "injection"}}
	report := DomainReport{}
	a := &LoopsAnalysis{Mature: true, InstanceTurns: 500}
	d.checkSilentGuards(context.Background(), &report, a)

	if len(report.Proposed) != 1 {
		t.Fatalf("want one inventory finding for the whole silent set, got %+v", report.Proposed)
	}
	if len(a.SilentGuards) != 2 || a.SilentGuards[0] != "injection" || a.SilentGuards[1] != "truthfulness" {
		t.Fatalf("SilentGuards = %v, want the two that never fired, sorted", a.SilentGuards)
	}
	// ONE finding for the set, never one per guard: per-guard findings would bury a real problem
	// under advisory noise.
	if strings.Count(report.Proposed[0].Summary, "never fired") != 1 {
		t.Errorf("the set must be reported once; got %q", report.Proposed[0].Summary)
	}
	if !strings.Contains(report.Proposed[0].Remediation, "inventory, not a defect") {
		t.Errorf("the finding must not present itself as a defect it cannot prove; got %q", report.Proposed[0].Remediation)
	}
}

// WHY BOTH KEYS: violations land under "violations" on the guard-contract events and under
// "guard_violations" on the finalize event. Reading one and not the other silently halves the
// evidence, and every guard recorded only under the missed key looks silent.
func TestFiredGuardNames_ReadsBothRecordedKeys(t *testing.T) {
	_, store := loopsFixture(t)
	recordGuardViolation(t, store, "turn-a", "violations", "alpha: reason")
	recordGuardViolation(t, store, "turn-b", "guard_violations", "beta: reason")

	fired, err := firedGuardNames(context.Background(), store)
	if err != nil {
		t.Fatalf("firedGuardNames: %v", err)
	}
	for _, name := range []string{"alpha", "beta"} {
		if !fired[name] {
			t.Errorf("guard %q fired and was recorded, but was not read back: %v", name, fired)
		}
	}
}

// WHY: with no guard set supplied, guessing at one would report guards that are not installed.
// Silence is the honest answer, and GuardsChecked staying 0 says so.
func TestCheckSilentGuards_DeclinesWithoutAGuardSet(t *testing.T) {
	cfg, store := loopsFixture(t)
	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	a := &LoopsAnalysis{Mature: true}
	d.checkSilentGuards(context.Background(), &report, a)
	if len(report.Proposed) != 0 || a.GuardsChecked != 0 {
		t.Fatalf("no guard set means no inventory; got %+v (checked=%d)", report.Proposed, a.GuardsChecked)
	}
}

// A stuck session the mechanic reports must also be one it can ACT on.
//
// The loops domain was entirely report-only: every finding carried a Remediation telling the
// operator to go and do it themselves. That is correct for a diagnosis the mechanic genuinely
// cannot settle (a job whose delivery channel was deleted needs a human to say which channel it
// should use instead), and wrong for one it can. Archiving a session that has been "active" with
// no message for weeks moves a row, deletes nothing, and needs no decision, so leaving it as advice
// was a dead end wearing a diagnosis. The charter is conclude -> recommend -> ACT.
func TestCheckStuckActiveSessions_ArchivesWhenTheOperatorAccepts(t *testing.T) {
	cfg, store := loopsFixture(t)
	insertSession(t, store, "stuck", "active", staleActiveSessionAge+48*time.Hour)
	insertSession(t, store, "busy", "active", time.Hour)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	d.checkStuckActiveSessions(context.Background(), &report, matureAnalysis(), true,
		Selection{"loops:stale-active-sessions": true})

	if len(report.Applied) != 1 {
		t.Fatalf("an accepted stuck-session finding must be applied, not merely proposed; "+
			"applied=%+v proposed=%+v failed=%+v", report.Applied, report.Proposed, report.Failed)
	}

	var stuck, busy string
	if err := store.QueryRowContext(context.Background(),
		`SELECT status FROM sessions WHERE id = 'stuck'`).Scan(&stuck); err != nil {
		t.Fatalf("read stuck session: %v", err)
	}
	if err := store.QueryRowContext(context.Background(),
		`SELECT status FROM sessions WHERE id = 'busy'`).Scan(&busy); err != nil {
		t.Fatalf("read busy session: %v", err)
	}
	if stuck != "archived" {
		t.Fatalf("stuck session status is %q, want archived: the finding was accepted and the "+
			"mechanic reported applying it", stuck)
	}
	if busy != "active" {
		t.Fatalf("a session messaged an hour ago is %q; the apply must act on exactly what the "+
			"proposal counted, not on every active session", busy)
	}
}

// Declining leaves the finding as a proposal and touches nothing. Per-item consent is the whole
// point of a key: an accepted finding acts, a declined one does not.
func TestCheckStuckActiveSessions_DeclinedChangesNothing(t *testing.T) {
	cfg, store := loopsFixture(t)
	insertSession(t, store, "stuck", "active", staleActiveSessionAge+48*time.Hour)

	d := loopsDomain{cfg: cfg, store: store}
	report := DomainReport{}
	d.checkStuckActiveSessions(context.Background(), &report, matureAnalysis(), true,
		Selection{"loops:stale-active-sessions": false})

	if len(report.Applied) != 0 || len(report.Proposed) != 1 {
		t.Fatalf("a declined finding must stay proposed and apply nothing; applied=%+v proposed=%+v",
			report.Applied, report.Proposed)
	}
	var status string
	if err := store.QueryRowContext(context.Background(),
		`SELECT status FROM sessions WHERE id = 'stuck'`).Scan(&status); err != nil {
		t.Fatalf("read session: %v", err)
	}
	if status != "active" {
		t.Fatalf("session status is %q after a DECLINED finding; consent was not honoured", status)
	}
}
