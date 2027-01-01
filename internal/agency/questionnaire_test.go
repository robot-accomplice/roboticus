package agency_test

import (
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
)

func TestPolicy_PauseSwitchBlocksAllUnaskedActions(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.Paused = true
	cfg.AgencyLevel = core.AgencyLevelProactive
	cfg.AutonomyLevel = core.AutonomyLevelAskForWrites

	d := agency.NewPolicy(cfg).Classify(agency.CandidateAction{
		ID:           "c1",
		Summary:      "Diagnose failed cron job",
		Scope:        "scheduler",
		ActionClass:  "diagnose",
		Risk:         "low",
		EvidenceRefs: []string{"cron_job:1"},
	})
	if d.Disposition != agency.DispositionBlocked {
		t.Fatalf("paused agency disposition = %q, want %q", d.Disposition, agency.DispositionBlocked)
	}
}

func TestPolicy_ClassifyWithBoundsEnforcesOperatorBoundsAndSafetyFloors(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelProactive
	cfg.AutonomyLevel = core.AutonomyLevelAskForWrites
	cfg.AllowedScopes = []string{"memory", "scheduler"}
	cfg.AllowedActionClasses = []string{"observe", "summarize", "diagnose", agency.ActionClassProposeIdea}

	pol := agency.NewPolicy(cfg)
	diag := agency.CandidateAction{
		ID:           "diag-1",
		Summary:      "Inspect failed job",
		Scope:        "scheduler",
		ActionClass:  "diagnose",
		Risk:         "low",
		EvidenceRefs: []string{"cron_job:1"},
	}

	// "never" bound blocks a normally execute_allowed read-only diagnosis.
	blocked := pol.ClassifyWithBounds(diag, []core.AgencyBound{
		{ScenarioID: "background_diagnosis", ActionClass: "diagnose", Posture: agency.BoundPostureNever},
	})
	if blocked.Disposition != agency.DispositionBlocked {
		t.Fatalf("never bound: got %q, want %q", blocked.Disposition, agency.DispositionBlocked)
	}

	// "confirm" bound degrades execute_allowed to requires_confirmation.
	confirm := pol.ClassifyWithBounds(diag, []core.AgencyBound{
		{ScenarioID: "background_diagnosis", ActionClass: "diagnose", Posture: agency.BoundPostureConfirm},
	})
	if confirm.Disposition != agency.DispositionRequiresConfirmation {
		t.Fatalf("confirm bound: got %q, want %q", confirm.Disposition, agency.DispositionRequiresConfirmation)
	}

	// Safety floor: even if an operator somehow passes "alone" for a financial candidate,
	// ClassifyWithBounds must still require confirmation.
	fin := diag
	fin.Financial = true
	finDecision := pol.ClassifyWithBounds(fin, []core.AgencyBound{
		{ScenarioID: "background_diagnosis", ActionClass: "diagnose", Posture: agency.BoundPostureAlone},
	})
	if finDecision.Disposition != agency.DispositionRequiresConfirmation {
		t.Fatalf("financial safety floor violated: got %q", finDecision.Disposition)
	}
}

func TestBoundsFromAnswers_RejectsSafetyFloorBypassAndUnknownScenarios(t *testing.T) {
	if _, err := agency.BoundsFromAnswers(map[string]string{"financial_or_sensitive": agency.BoundPostureAlone}, "questionnaire"); err == nil {
		t.Fatal("expected error when attempting to set alone on safety-floor scenario")
	}
	if _, err := agency.BoundsFromAnswers(map[string]string{"does_not_exist": agency.BoundPostureConfirm}, "questionnaire"); err == nil {
		t.Fatal("expected error for unknown scenario")
	}
	// proactive_ideas only allows propose_only and never (it has no executor); alone and confirm must be rejected.
	for _, bad := range []string{agency.BoundPostureAlone, agency.BoundPostureConfirm} {
		if _, err := agency.BoundsFromAnswers(map[string]string{"proactive_ideas": bad}, "conversation"); err == nil {
			t.Fatalf("expected error for proactive_ideas -> %q (not in sc.Options)", bad)
		}
	}
	// booking_cancelled does not allow alone.
	if _, err := agency.BoundsFromAnswers(map[string]string{"booking_cancelled": agency.BoundPostureAlone}, "conversation"); err == nil {
		t.Fatal("expected error for booking_cancelled -> alone (not in sc.Options)")
	}
	bounds, err := agency.BoundsFromAnswers(map[string]string{
		"booking_cancelled": agency.BoundPostureProposeOnly,
		"proactive_ideas":   agency.BoundPostureProposeOnly,
	}, "questionnaire")
	if err != nil || len(bounds) != 2 {
		t.Fatalf("valid answers failed: bounds=%+v err=%v", bounds, err)
	}
}

func TestEffectivePosture_UsesStoredBoundOrScenarioDefault(t *testing.T) {
	eff, ok := agency.EffectivePosture("proactive_ideas", nil)
	if !ok || eff != agency.BoundPostureProposeOnly {
		t.Fatalf("default effective posture = (%q, %v), want (%q, true)", eff, ok, agency.BoundPostureProposeOnly)
	}
	eff, ok = agency.EffectivePosture("proactive_ideas", []core.AgencyBound{
		{ScenarioID: "proactive_ideas", ActionClass: agency.ActionClassProposeIdea, Posture: agency.BoundPostureNever},
	})
	if !ok || eff != agency.BoundPostureNever {
		t.Fatalf("stored effective posture = (%q, %v), want (%q, true)", eff, ok, agency.BoundPostureNever)
	}
	if _, ok := agency.EffectivePosture("unknown_scenario", nil); ok {
		t.Fatal("expected false for unknown scenario")
	}
}
