package daemon

import (
	"context"
	"testing"

	"roboticus/internal/agency"
	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/core"
)

func TestTriggerAgencyAfterDreaming_QueuesOnNonEmptyReport(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.Paused = false

	d := &Daemon{
		cfg:             &cfg,
		agencySvc:       agency.NewService(cfg.Agency, nil),
		agencyTriggerCh: make(chan struct{}, 1),
	}

	if d.triggerAgencyAfterDreaming(agentmemory.ConsolidationReport{}) {
		t.Fatal("empty consolidation report must not trigger agency evaluation")
	}
	if len(d.agencyTriggerCh) != 0 {
		t.Fatalf("expected 0 queued triggers after empty report, got %d", len(d.agencyTriggerCh))
	}

	if !d.triggerAgencyAfterDreaming(agentmemory.ConsolidationReport{EpisodesSummarized: 1}) {
		t.Fatal("non-empty consolidation report must trigger agency evaluation")
	}
	if len(d.agencyTriggerCh) != 1 {
		t.Fatalf("expected 1 queued trigger, got %d", len(d.agencyTriggerCh))
	}

	// A second trigger while one is already queued must coalesce without blocking.
	if d.triggerAgencyAfterDreaming(agentmemory.ConsolidationReport{FactsExtracted: 2}) {
		t.Fatal("second trigger while already queued should coalesce and return false")
	}
}

func TestTriggerAgencyAfterDreaming_SkipsWhenPausedOrStopping(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.Paused = true

	d := &Daemon{
		cfg:             &cfg,
		agencySvc:       agency.NewService(cfg.Agency, nil),
		agencyTriggerCh: make(chan struct{}, 1),
	}
	if d.triggerAgencyAfterDreaming(agentmemory.ConsolidationReport{Promoted: 1}) {
		t.Fatal("paused agency must not trigger after dreaming")
	}

	cfg.Agency.Paused = false
	d.stopping.Store(true)
	if d.triggerAgencyAfterDreaming(agentmemory.ConsolidationReport{Promoted: 1}) {
		t.Fatal("stopping daemon must not trigger agency after dreaming")
	}
}

func TestStartAgencyEvaluationLoop_DrainsDreamingTrigger(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.Enabled = true
	cfg.Agency.CadenceMinutes = 60 // long cadence so only the dreaming trigger fires

	d := &Daemon{
		cfg:       &cfg,
		agencySvc: agency.NewService(cfg.Agency, nil),
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.startAgencyEvaluationLoop(ctx)
	if !d.triggerAgencyAfterDreaming(agentmemory.ConsolidationReport{Indexed: 1}) {
		t.Fatal("expected trigger to queue against live agency loop")
	}
	cancel()
	d.wg.Wait()
}
