package daemon

import (
	"testing"
	"time"

	"roboticus/internal/agency"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/schedule"
)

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
