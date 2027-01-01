package configstate

import (
	"testing"

	"roboticus/internal/core"
)

// findSystemJob returns the named job from the enumerated list, failing if absent.
func findSystemJob(t *testing.T, jobs []SystemJob, name string) SystemJob {
	t.Helper()
	for _, j := range jobs {
		if j.Name == name {
			return j
		}
	}
	t.Fatalf("system job %q not found in %d jobs", name, len(jobs))
	return SystemJob{}
}

func TestEnumerateSystemJobs_DerivesIntervalsAndEnabled(t *testing.T) {
	cfg := &core.Config{}
	cfg.Heartbeat.MemoryIntervalSeconds = 120
	cfg.Heartbeat.TreasuryIntervalSeconds = 300
	cfg.Heartbeat.MaintenanceIntervalSeconds = 900

	jobs := EnumerateSystemJobs(cfg)

	mem := findSystemJob(t, jobs, "Memory curation")
	if !mem.Enabled {
		t.Error("memory curation must always be enabled")
	}
	if mem.Cadence != "every 2m" {
		t.Errorf("memory cadence: got %q want %q", mem.Cadence, "every 2m")
	}
	if mem.IntervalMS != 120000 {
		t.Errorf("memory interval_ms: got %d want 120000", mem.IntervalMS)
	}

	treas := findSystemJob(t, jobs, "Treasury refresh")
	if !treas.Enabled {
		t.Error("treasury must be enabled when TreasuryIntervalSeconds > 0")
	}
	if treas.Cadence != "every 5m" {
		t.Errorf("treasury cadence: got %q want %q", treas.Cadence, "every 5m")
	}

	maint := findSystemJob(t, jobs, "Maintenance")
	if !maint.Enabled {
		t.Error("maintenance must be enabled when MaintenanceIntervalSeconds > 0")
	}
	if maint.Cadence != "every 15m" {
		t.Errorf("maintenance cadence: got %q want %q", maint.Cadence, "every 15m")
	}
}

func TestEnumerateSystemJobs_TreasuryDisabledWhenIntervalZero(t *testing.T) {
	cfg := &core.Config{}
	cfg.Heartbeat.TreasuryIntervalSeconds = 0 // disabled

	treas := findSystemJob(t, EnumerateSystemJobs(cfg), "Treasury refresh")
	if treas.Enabled {
		t.Error("treasury must be disabled when TreasuryIntervalSeconds == 0")
	}
	if treas.Cadence != "" {
		t.Errorf("disabled treasury must have no cadence, got %q", treas.Cadence)
	}
	if treas.IntervalMS != 0 {
		t.Errorf("disabled treasury must have zero interval, got %d", treas.IntervalMS)
	}
}

func TestEnumerateSystemJobs_FallbackToIntervalSeconds(t *testing.T) {
	cfg := &core.Config{}
	// No domain-specific seconds; only the shared IntervalSeconds is set. Both
	// memory and maintenance must fall back to it (mirrors the daemon helpers).
	cfg.Heartbeat.IntervalSeconds = 60

	jobs := EnumerateSystemJobs(cfg)

	mem := findSystemJob(t, jobs, "Memory curation")
	if mem.Cadence != "every 1m" {
		t.Errorf("memory fallback cadence: got %q want %q", mem.Cadence, "every 1m")
	}

	maint := findSystemJob(t, jobs, "Maintenance")
	if !maint.Enabled {
		t.Error("maintenance must be enabled via IntervalSeconds fallback")
	}
	if maint.Cadence != "every 1m" {
		t.Errorf("maintenance fallback cadence: got %q want %q", maint.Cadence, "every 1m")
	}
}

func TestEnumerateSystemJobs_MemoryDefaultsToHourly(t *testing.T) {
	cfg := &core.Config{} // no heartbeat config at all
	mem := findSystemJob(t, EnumerateSystemJobs(cfg), "Memory curation")
	if !mem.Enabled {
		t.Error("memory curation must remain enabled with no config (1h default)")
	}
	if mem.Cadence != "every 1h" {
		t.Errorf("memory default cadence: got %q want %q", mem.Cadence, "every 1h")
	}

	// Maintenance has no default: with nothing set it is disabled.
	maint := findSystemJob(t, EnumerateSystemJobs(cfg), "Maintenance")
	if maint.Enabled {
		t.Error("maintenance must be disabled when no interval is configured")
	}
}

func TestEnumerateSystemJobs_NilConfig(t *testing.T) {
	if jobs := EnumerateSystemJobs(nil); len(jobs) != 0 {
		t.Errorf("nil config must yield no jobs, got %d", len(jobs))
	}
}
