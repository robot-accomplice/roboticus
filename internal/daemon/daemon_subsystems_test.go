package daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"roboticus/internal/agency"
	"roboticus/internal/api"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
	"roboticus/internal/testutil"
)

type agencySubsystemFakeProvider struct {
	candidates []agency.CandidateAction
}

func (p agencySubsystemFakeProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]agency.CandidateAction, error) {
	return p.candidates, nil
}

type agencySubsystemFakeAudit struct{}

func (agencySubsystemFakeAudit) RecordDecision(ctx context.Context, decision agency.Decision, cfg core.AgencyConfig, outcome string) (string, error) {
	return "audit-" + decision.CandidateID, nil
}

type agencySubsystemFakeRunner struct {
	calls  int
	err    error
	inputs []pipeline.Input
}

func (r *agencySubsystemFakeRunner) Run(ctx context.Context, cfg pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.calls++
	r.inputs = append(r.inputs, input)
	if r.err != nil {
		return nil, r.err
	}
	return &pipeline.Outcome{Content: "executed"}, nil
}

func TestConsolidationHeartbeatInterval_PrefersMemoryInterval(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Heartbeat.IntervalSeconds = 300
	cfg.Heartbeat.MemoryIntervalSeconds = 90

	d := &Daemon{cfg: &cfg}
	if got := d.consolidationHeartbeatInterval(); got != 90*time.Second {
		t.Fatalf("interval = %v, want %v", got, 90*time.Second)
	}
}

func TestConsolidationHeartbeatInterval_FallsBackToGlobalHeartbeat(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Heartbeat.IntervalSeconds = 180
	cfg.Heartbeat.MemoryIntervalSeconds = 0

	d := &Daemon{cfg: &cfg}
	if got := d.consolidationHeartbeatInterval(); got != 180*time.Second {
		t.Fatalf("interval = %v, want %v", got, 180*time.Second)
	}
}

func TestConsolidationHeartbeatInterval_FallsBackToOneHour(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Heartbeat.IntervalSeconds = 0
	cfg.Heartbeat.MemoryIntervalSeconds = 0

	d := &Daemon{cfg: &cfg}
	if got := d.consolidationHeartbeatInterval(); got != time.Hour {
		t.Fatalf("interval = %v, want %v", got, time.Hour)
	}
}

func TestNewConsolidationHeartbeat_ConfiguresMemoryTaskAndIntervals(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Heartbeat.IntervalSeconds = 0
	cfg.Heartbeat.MemoryIntervalSeconds = 120

	d := &Daemon{cfg: &cfg}
	heartbeat, intervals, tickCtxFn := d.newConsolidationHeartbeat()
	if heartbeat == nil {
		t.Fatal("heartbeat should not be nil")
	}
	if len(heartbeat.Tasks()) != 1 {
		t.Fatalf("task count = %d, want 1", len(heartbeat.Tasks()))
	}
	if heartbeat.Tasks()[0].Kind() != schedule.TaskMemoryPrune {
		t.Fatalf("task kind = %q, want %q", heartbeat.Tasks()[0].Kind(), schedule.TaskMemoryPrune)
	}
	if intervals.Memory != 120*time.Second {
		t.Fatalf("memory interval = %v, want %v", intervals.Memory, 120*time.Second)
	}
	tctx := tickCtxFn()
	if tctx == nil {
		t.Fatal("tick context should not be nil")
	}
	if tctx.Timestamp.IsZero() {
		t.Fatal("tick context timestamp should be set")
	}
}

func TestAgencyEvaluationEnabled_RequiresConfigAndService(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true

	if (&Daemon{cfg: &cfg}).agencyEvaluationEnabled() {
		t.Fatal("agency evaluation should require constructed agency service")
	}
	if !(&Daemon{cfg: &cfg, agencySvc: agency.NewService(cfg.Agency, nil)}).agencyEvaluationEnabled() {
		t.Fatal("agency evaluation should be enabled when config and service are present")
	}
	cfg.Agency.Enabled = false
	if (&Daemon{cfg: &cfg, agencySvc: agency.NewService(cfg.Agency, nil)}).agencyEvaluationEnabled() {
		t.Fatal("disabled agency config should not start evaluation")
	}
}

func TestAgencyCadenceInterval_UsesConfiguredMinutes(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.CadenceMinutes = 15
	if got := (&Daemon{cfg: &cfg}).agencyCadenceInterval(); got != 15*time.Minute {
		t.Fatalf("interval = %v, want 15m", got)
	}

	cfg.Agency.CadenceMinutes = 0
	if got := (&Daemon{cfg: &cfg}).agencyCadenceInterval(); got != time.Hour {
		t.Fatalf("fallback interval = %v, want 1h", got)
	}
}

func TestApplyAgencyRuntimeConfig_RebindsServiceAndLoopWithoutRestart(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = false
	store := testutil.TempStore(t)
	runtimeCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d := &Daemon{
		cfg:        &cfg,
		store:      store,
		eventBus:   api.NewEventBus(4),
		runtimeCtx: runtimeCtx,
	}

	enabled := cfg.Agency
	enabled.Enabled = true
	enabled.AgencyLevel = core.AgencyLevelAggressive
	enabled.AutonomyLevel = core.AutonomyLevelNeverAsk
	enabled.CadenceMinutes = 1
	status, err := d.applyAgencyRuntimeConfig(context.Background(), enabled)
	if err != nil {
		t.Fatalf("apply enabled agency runtime config: %v", err)
	}
	if status["restart_required"] != false || status["loop_active"] != true {
		t.Fatalf("enabled runtime status = %#v, want active loop without restart", status)
	}
	if d.agencySvc == nil || d.agencyLoopCancel == nil {
		t.Fatal("agency runtime apply did not construct service and start cadence loop")
	}

	disabled := enabled
	disabled.Enabled = false
	status, err = d.applyAgencyRuntimeConfig(context.Background(), disabled)
	if err != nil {
		t.Fatalf("apply disabled agency runtime config: %v", err)
	}
	if status["loop_active"] != false {
		t.Fatalf("disabled runtime status = %#v, want inactive loop", status)
	}
	if d.agencyLoopCancel != nil {
		t.Fatal("disabling agency did not stop cadence loop")
	}
	cancel()
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("agency loop did not stop after runtime config disable")
	}
}

func TestRunAgencyEvaluation_ExecutesApprovedCandidatesThroughPipelineRunner(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.AgencyLevel = core.AgencyLevelBalanced
	cfg.Agency.AutonomyLevel = core.AutonomyLevelAskForWrites
	cfg.Agency.AllowedScopes = []string{"tasks"}
	cfg.Agency.AllowedActionClasses = []string{"diagnose", "queue_scheduler_job"}

	runner := &agencySubsystemFakeRunner{}
	svc := agency.NewService(
		cfg.Agency,
		agencySubsystemFakeAudit{},
		agencySubsystemFakeProvider{candidates: []agency.CandidateAction{
			{
				ID:                 "read-only",
				Summary:            "Inspect stale tasks",
				Scope:              "tasks",
				ActionClass:        "diagnose",
				MinimumAgencyLevel: core.AgencyLevelConservative,
				Risk:               "low",
				EvidenceRefs:       []string{"task:stale"},
			},
			{
				ID:                 "write-action",
				Summary:            "Queue scheduler catch-up",
				Scope:              "tasks",
				ActionClass:        "queue_scheduler_job",
				MinimumAgencyLevel: core.AgencyLevelConservative,
				Risk:               "low",
				EvidenceRefs:       []string{"cron:missed"},
				RequiresWrite:      true,
			},
		}},
	)

	(&Daemon{cfg: &cfg, agencySvc: svc, agencyRunner: runner}).runAgencyEvaluation(context.Background())

	if runner.calls != 1 {
		t.Fatalf("pipeline executions = %d, want 1", runner.calls)
	}
	if got := runner.inputs[0].Platform; got != "agency" {
		t.Fatalf("platform = %q, want agency", got)
	}
	if !strings.Contains(runner.inputs[0].Content, "Inspect stale tasks") {
		t.Fatalf("execution prompt did not contain approved candidate: %q", runner.inputs[0].Content)
	}
	if strings.Contains(runner.inputs[0].Content, "Queue scheduler catch-up") {
		t.Fatalf("execution prompt included confirmation-gated candidate: %q", runner.inputs[0].Content)
	}
}

func TestRunAgencyEvaluation_BoundsExecutionsByConfiguredConcurrency(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.AgencyLevel = core.AgencyLevelBalanced
	cfg.Agency.AutonomyLevel = core.AutonomyLevelAskForWrites
	cfg.Agency.MaxConcurrentTasks = 2
	cfg.Agency.AllowedScopes = []string{"tasks"}
	cfg.Agency.AllowedActionClasses = []string{"diagnose"}

	runner := &agencySubsystemFakeRunner{}
	svc := agency.NewService(
		cfg.Agency,
		agencySubsystemFakeAudit{},
		agencySubsystemFakeProvider{candidates: []agency.CandidateAction{
			{
				ID:                 "candidate-1",
				Summary:            "Inspect stale task one",
				Scope:              "tasks",
				ActionClass:        "diagnose",
				MinimumAgencyLevel: core.AgencyLevelConservative,
				Risk:               "low",
				EvidenceRefs:       []string{"task:stale:1"},
			},
			{
				ID:                 "candidate-2",
				Summary:            "Inspect stale task two",
				Scope:              "tasks",
				ActionClass:        "diagnose",
				MinimumAgencyLevel: core.AgencyLevelConservative,
				Risk:               "low",
				EvidenceRefs:       []string{"task:stale:2"},
			},
			{
				ID:                 "candidate-3",
				Summary:            "Inspect stale task three",
				Scope:              "tasks",
				ActionClass:        "diagnose",
				MinimumAgencyLevel: core.AgencyLevelConservative,
				Risk:               "low",
				EvidenceRefs:       []string{"task:stale:3"},
			},
		}},
	)

	(&Daemon{cfg: &cfg, agencySvc: svc, agencyRunner: runner}).runAgencyEvaluation(context.Background())

	if runner.calls != cfg.Agency.MaxConcurrentTasks {
		t.Fatalf("pipeline executions = %d, want bounded execution count %d", runner.calls, cfg.Agency.MaxConcurrentTasks)
	}
}

func TestExecuteAgencyDecision_PublishesRuntimeOutcomeEvent(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.NotificationPolicy = core.AgencyNotificationSummaryOnly
	// The execute boundary re-gates against current config (D3 payoff), so the
	// daemon config must admit this diagnose/tasks decision for it to reach the
	// runner and surface the execution_failed outcome this test verifies.
	cfg.Agency.Enabled = true
	cfg.Agency.AgencyLevel = core.AgencyLevelBalanced
	cfg.Agency.AutonomyLevel = core.AutonomyLevelAskForWrites
	bus := api.NewEventBus(4)
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)

	runner := &agencySubsystemFakeRunner{err: errors.New("typed failure")}
	result := agency.EvaluationResult{
		AuditID: "audit-1",
		Decision: agency.Decision{
			CandidateID:  "candidate-1",
			Summary:      "Inspect blocked task",
			Scope:        "tasks",
			ActionClass:  "diagnose",
			Disposition:  agency.DispositionExecuteAllowed,
			Reason:       "runtime policy allowed read-only diagnosis",
			EvidenceRefs: []string{"task:blocked"},
		},
	}

	(&Daemon{cfg: &cfg, agencyRunner: runner, eventBus: bus}).executeAgencyDecision(context.Background(), result)

	deadline := time.After(10 * time.Second)
	for {
		select {
		case event := <-events:
			if strings.Contains(event, `"type":"agency.outcome"`) {
				if !strings.Contains(event, `"outcome":"execution_failed"`) {
					t.Fatalf("agency outcome event missing failure outcome: %s", event)
				}
				if !strings.Contains(event, `"origin":"runtime"`) {
					t.Fatalf("agency outcome event missing runtime origin: %s", event)
				}
				if !strings.Contains(event, "Agency action failed: Inspect blocked task") {
					t.Fatalf("agency outcome event missing operator text: %s", event)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for agency outcome event")
		}
	}
}

func TestExecuteAgencyDecision_SilentAuditDoesNotPublishOutcomeEvent(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.NotificationPolicy = core.AgencyNotificationSilentAudit
	bus := api.NewEventBus(4)
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)

	result := agency.EvaluationResult{
		AuditID: "audit-1",
		Decision: agency.Decision{
			CandidateID: "candidate-1",
			Summary:     "Inspect blocked task",
			Scope:       "tasks",
			ActionClass: "diagnose",
			Disposition: agency.DispositionExecuteAllowed,
			Reason:      "runtime policy allowed read-only diagnosis",
		},
	}

	(&Daemon{cfg: &cfg, agencyRunner: &agencySubsystemFakeRunner{}, eventBus: bus}).executeAgencyDecision(context.Background(), result)

	select {
	case event := <-events:
		t.Fatalf("silent audit policy published unexpected event: %s", event)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestMaintenanceHeartbeatEnabled_RequiresConfiguredInterval(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Heartbeat.IntervalSeconds = 0
	cfg.Heartbeat.MaintenanceIntervalSeconds = 0

	d := &Daemon{cfg: &cfg}
	if d.maintenanceHeartbeatEnabled() {
		t.Fatal("maintenance heartbeat should be disabled")
	}
}

func TestTreasuryRefreshEnabled_RequiresDedicatedInterval(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Heartbeat.IntervalSeconds = 300
	cfg.Heartbeat.TreasuryIntervalSeconds = 0

	d := &Daemon{cfg: &cfg}
	if d.treasuryRefreshEnabled() {
		t.Fatal("treasury refresh should be disabled without a dedicated interval")
	}
}

func TestTreasuryRefreshInterval_UsesDedicatedIntervalOnly(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Heartbeat.IntervalSeconds = 60
	cfg.Heartbeat.TreasuryIntervalSeconds = 300

	d := &Daemon{cfg: &cfg}
	if got := d.treasuryRefreshInterval(); got != 300*time.Second {
		t.Fatalf("interval = %v, want %v", got, 300*time.Second)
	}
}

func TestNewTreasuryRefresh_ConfiguresTreasuryTaskAndIntervals(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Database.Path = t.TempDir() + "/treasury.db"
	cfg.Heartbeat.TreasuryIntervalSeconds = 300

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer func() { _ = d.Stop(nil) }()

	heartbeat, intervals, tickCtxFn := d.newTreasuryRefresh()
	if heartbeat == nil {
		t.Fatal("heartbeat should not be nil")
	}
	if len(heartbeat.Tasks()) != 1 {
		t.Fatalf("task count = %d, want 1", len(heartbeat.Tasks()))
	}
	if heartbeat.Tasks()[0].Kind() != schedule.TaskSurvivalCheck {
		t.Fatalf("task kind = %q, want %q", heartbeat.Tasks()[0].Kind(), schedule.TaskSurvivalCheck)
	}
	if intervals.Financial != 300*time.Second {
		t.Fatalf("financial interval = %v, want %v", intervals.Financial, 300*time.Second)
	}
	tctx := tickCtxFn()
	if tctx == nil || tctx.Timestamp.IsZero() {
		t.Fatal("tick context should be populated")
	}
}

func TestMaintenanceHeartbeatInterval_PrefersMaintenanceInterval(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Heartbeat.IntervalSeconds = 300
	cfg.Heartbeat.MaintenanceIntervalSeconds = 75

	d := &Daemon{cfg: &cfg}
	if got := d.maintenanceHeartbeatInterval(); got != 75*time.Second {
		t.Fatalf("interval = %v, want %v", got, 75*time.Second)
	}
}

func TestNewMaintenanceHeartbeat_ConfiguresMaintenanceTaskAndIntervals(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Database.Path = t.TempDir() + "/sched.db"
	cfg.Heartbeat.IntervalSeconds = 0
	cfg.Heartbeat.MaintenanceIntervalSeconds = 150

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer func() { _ = d.Stop(nil) }()

	heartbeat, intervals, tickCtxFn := d.newMaintenanceHeartbeat()
	if heartbeat == nil {
		t.Fatal("heartbeat should not be nil")
	}
	if len(heartbeat.Tasks()) != 1 {
		t.Fatalf("task count = %d, want 1", len(heartbeat.Tasks()))
	}
	if heartbeat.Tasks()[0].Kind() != schedule.TaskCacheEvict {
		t.Fatalf("task kind = %q, want %q", heartbeat.Tasks()[0].Kind(), schedule.TaskCacheEvict)
	}
	if intervals.Memory != 150*time.Second {
		t.Fatalf("maintenance interval = %v, want %v", intervals.Memory, 150*time.Second)
	}
	tctx := tickCtxFn()
	if tctx == nil || tctx.Timestamp.IsZero() {
		t.Fatal("tick context should be populated")
	}
}

func TestEnqueueCronOutcomeForDelivery_RequiresRecipientForPushDelivery(t *testing.T) {
	dq := channel.NewDeliveryQueue(nil)
	job := &schedule.CronJob{
		ID:              "cron-1",
		Name:            "daily-check",
		DeliveryMode:    "push",
		DeliveryChannel: "telegram",
	}

	err := enqueueCronOutcomeForDelivery(dq, job, "hello")
	if err == nil {
		t.Fatal("expected missing recipient to fail")
	}
	if got := len(dq.DrainReady()); got != 0 {
		t.Fatalf("queue should remain empty, got %d items", got)
	}
}
