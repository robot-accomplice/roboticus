package daemon

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/testutil"
)

type budgetErrorRunner struct {
	err error
}

func (r budgetErrorRunner) Run(_ context.Context, _ pipeline.Config, _ pipeline.Input) (*pipeline.Outcome, error) {
	return nil, r.err
}

// TestDaemon_AutoPauseAgencyForBudget_PausesConfigStopsLoopAndNotifiesOnce verifies
// KOP-50: tripping the agency cloud spend guard pauses runtime agency config,
// cancels the active evaluation loop, disables future ticks, and emits exactly
// one operator notification even if triggered repeatedly.
func TestDaemon_AutoPauseAgencyForBudget_PausesConfigStopsLoopAndNotifiesOnce(t *testing.T) {
	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.Paused = false
	cfg.Agency.AgencyLevel = core.AgencyLevelBalanced
	cfg.Agency.NotificationPolicy = core.AgencyNotificationEveryAction

	loopCtx, cancel := context.WithCancel(context.Background())
	bus := api.NewEventBus(16)
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)
	d := &Daemon{
		cfg:              &cfg,
		store:            store,
		agencySvc:        agency.NewService(cfg.Agency, db.NewAgencyRepository(store)),
		agencyLoopCancel: cancel,
		eventBus:         bus,
	}

	if !d.agencyEvaluationEnabled() {
		t.Fatal("expected agencyEvaluationEnabled() = true before auto-pause")
	}

	d.autoPauseAgencyForBudget("agency cloud token cap reached: used 1200 of 1000 tokens in the last 24h")

	if !d.currentConfig().Agency.Paused {
		t.Fatal("expected Agency.Paused = true after autoPauseAgencyForBudget")
	}
	if d.agencyEvaluationEnabled() {
		t.Fatal("expected agencyEvaluationEnabled() = false while paused")
	}
	if loopCtx.Err() == nil {
		t.Fatal("expected active agency loop context to be cancelled on auto-pause")
	}

	// Second call while already paused must be a no-op (no duplicate notification).
	d.autoPauseAgencyForBudget("duplicate trigger")

	outcomeEvents := 0
	for {
		select {
		case ev := <-events:
			if strings.Contains(ev, `"outcome":"execution_paused_budget"`) {
				outcomeEvents++
			}
		default:
			goto done
		}
	}
done:
	if outcomeEvents != 1 {
		t.Fatalf("execution_paused_budget events = %d, want 1", outcomeEvents)
	}
}

// TestDaemon_RunAgencyDecision_BudgetExceededRecordsPausedOutcome verifies that
// when an agency turn fails with ErrAgencyCloudBudgetExceeded — even after the
// loop context was cancelled by auto-pause — the decision audit row records
// execution_paused_budget instead of failing the DB write on context.Canceled.
func TestDaemon_RunAgencyDecision_BudgetExceededRecordsPausedOutcome(t *testing.T) {
	store := testutil.TempStore(t)
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.NotificationPolicy = core.AgencyNotificationEveryAction

	repo := db.NewAgencyRepository(store)
	dec := agency.Decision{
		CandidateID: "cand-budget",
		Summary:     "Diagnose stale task",
		Scope:       "tasks",
		ActionClass: "diagnose",
		Disposition: agency.DispositionExecuteAllowed,
		Reason:      "allowed",
	}
	auditID, err := repo.RecordDecision(context.Background(), dec, cfg.Agency, "ready_to_execute")
	if err != nil {
		t.Fatalf("RecordDecision: %v", err)
	}

	bus := api.NewEventBus(16)
	d := &Daemon{
		cfg:          &cfg,
		store:        store,
		agencyRunner: budgetErrorRunner{err: fmt.Errorf("%w: %w: cap reached", core.ErrPolicy, llm.ErrAgencyCloudBudgetExceeded)},
		eventBus:     bus,
	}

	// Simulate the loop context already cancelled by autoPauseAgencyForBudget mid-turn.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	d.runAgencyDecision(cancelledCtx, agency.EvaluationResult{
		Decision: dec,
		AuditID:  auditID,
		Outcome:  "ready_to_execute",
	})

	var gotOutcome string
	if err := store.QueryRowContext(context.Background(),
		`SELECT outcome FROM agency_decisions WHERE id = ?`, auditID).Scan(&gotOutcome); err != nil {
		t.Fatalf("query agency_decisions: %v", err)
	}
	if gotOutcome != agencyBudgetPausedOutcome {
		t.Fatalf("outcome = %q, want %q", gotOutcome, agencyBudgetPausedOutcome)
	}
}
