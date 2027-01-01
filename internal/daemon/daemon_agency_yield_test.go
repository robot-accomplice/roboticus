package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/agency"
	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func TestExecuteAgencyDecision_YieldedToTurnRecordsCleanDeferral(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Agency.NotificationPolicy = core.AgencyNotificationSummaryOnly
	cfg.Agency.Enabled = true
	cfg.Agency.AgencyLevel = core.AgencyLevelBalanced
	cfg.Agency.AutonomyLevel = core.AutonomyLevelAskForWrites

	bus := api.NewEventBus(4)
	events := bus.Subscribe()
	defer bus.Unsubscribe(events)

	runner := &agencySubsystemFakeRunner{err: llm.ErrYieldedToTurn}
	result := agency.EvaluationResult{
		AuditID: "audit-yield-1",
		Decision: agency.Decision{
			CandidateID:  "candidate-yield-1",
			Summary:      "Inspect stale tasks",
			Scope:        "tasks",
			ActionClass:  "diagnose",
			Disposition:  agency.DispositionExecuteAllowed,
			Reason:       "runtime policy allowed read-only diagnosis",
			EvidenceRefs: []string{"task:stale"},
		},
	}

	(&Daemon{cfg: &cfg, agencyRunner: runner, eventBus: bus}).executeAgencyDecision(context.Background(), result)

	deadline := time.After(10 * time.Second)
	for {
		select {
		case event := <-events:
			if strings.Contains(event, `"type":"agency.outcome"`) {
				if !strings.Contains(event, `"outcome":"execution_deferred_interactive"`) {
					t.Fatalf("agency outcome event should record clean deferral, got: %s", event)
				}
				if strings.Contains(event, `"outcome":"execution_failed"`) {
					t.Fatalf("yielded agency turn must not record execution_failed: %s", event)
				}
				if !strings.Contains(event, "Agency action deferred while an interactive turn uses the local model: Inspect stale tasks") {
					t.Fatalf("agency outcome event missing deferred operator text: %s", event)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for agency outcome event")
		}
	}
}
