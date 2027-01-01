package daemon

import (
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
)

// Re-gate (D3 payoff): the decision basis restored at execute time must be
// consulted, not ignored. A decision that admitted execution when it was made
// must be REFUSED at the execute boundary if the CURRENT config no longer
// admits it (operator tightened policy between decision and execution).

func decisionAdmittingExecution(t *testing.T) agency.Decision {
	t.Helper()
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	cfg.AutonomyLevel = core.AutonomyLevelAskForSensitive

	decision := agency.NewPolicy(cfg).Classify(agency.CandidateAction{
		ID:           "scheduler-diagnose-1",
		Summary:      "Investigate failed scheduler job",
		Scope:        "scheduler",
		ActionClass:  "diagnose",
		Risk:         "low",
		EvidenceRefs: []string{"cron_job:1"},
	})
	if decision.Disposition != agency.DispositionExecuteAllowed {
		t.Fatalf("setup: decision = %q, want execute_allowed", decision.Disposition)
	}
	return decision
}

func TestAgencyRegate_RefusesWhenConfigTightened(t *testing.T) {
	decision := decisionAdmittingExecution(t)

	// Operator removed the scope between decision time and execution. The
	// restored basis still says diagnose/read-only, but current config no longer
	// allows the scope, so execution must be refused.
	current := core.DefaultConfig().Agency
	current.Enabled = true
	current.AgencyLevel = core.AgencyLevelAggressive
	current.AutonomyLevel = core.AutonomyLevelAskForSensitive
	current.AllowedScopes = []string{"tasks", "memory"} // dropped "scheduler"

	if agencyDecisionStillAdmitsExecution(current, nil, decision) {
		t.Fatal("re-gate admitted execution after the scope was removed from current config")
	}
}

func TestAgencyRegate_RefusesWhenAutonomyLowered(t *testing.T) {
	// A write/external candidate that executed under ask_for_sensitive must be
	// refused once autonomy is lowered to ask_for_writes (which gates writes).
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	cfg.AutonomyLevel = core.AutonomyLevelAskForSensitive
	decision := agency.NewPolicy(cfg).Classify(agency.CandidateAction{
		ID:             "tasks-write-1",
		Summary:        "Apply a routine task update",
		Scope:          "tasks",
		ActionClass:    "summarize",
		Risk:           "low",
		EvidenceRefs:   []string{"task:1"},
		RequiresWrite:  true,
		ExternalEffect: false,
	})
	if decision.Disposition != agency.DispositionExecuteAllowed {
		t.Fatalf("setup: decision = %q, want execute_allowed", decision.Disposition)
	}

	current := cfg
	current.AutonomyLevel = core.AutonomyLevelAskForWrites
	if agencyDecisionStillAdmitsExecution(current, nil, decision) {
		t.Fatal("re-gate admitted a write action after autonomy was lowered to ask_for_writes")
	}
}

func TestAgencyRegate_AdmitsStillValidDecision(t *testing.T) {
	decision := decisionAdmittingExecution(t)

	// Config unchanged: a still-valid decision must execute normally.
	current := core.DefaultConfig().Agency
	current.Enabled = true
	current.AgencyLevel = core.AgencyLevelAggressive
	current.AutonomyLevel = core.AutonomyLevelAskForSensitive

	if !agencyDecisionStillAdmitsExecution(current, nil, decision) {
		t.Fatal("re-gate refused a decision that current config still admits")
	}
}

// A bound saved after the decision was made must refuse execution at the
// execute boundary, the same as a tightened config.
func TestAgencyRegate_RefusesWhenOperatorBoundForbids(t *testing.T) {
	decision := decisionAdmittingExecution(t)
	current := core.DefaultConfig().Agency
	current.Enabled = true
	current.AgencyLevel = core.AgencyLevelAggressive
	current.AutonomyLevel = core.AutonomyLevelAskForSensitive
	bounds := []core.AgencyBound{{ScenarioID: "background_diagnosis", ActionClass: "diagnose", Posture: agency.BoundPostureConfirm}}
	if agencyDecisionStillAdmitsExecution(current, bounds, decision) {
		t.Fatal("re-gate admitted execution that an operator bound now requires confirmation for")
	}
	if !agencyDecisionStillAdmitsExecution(current, nil, decision) {
		t.Fatal("setup: decision should still execute without the bound")
	}
}

// Pausing after the decision was made must refuse execution at the boundary.
func TestAgencyRegate_RefusesWhenPaused(t *testing.T) {
	decision := decisionAdmittingExecution(t)
	current := core.DefaultConfig().Agency
	current.Enabled = true
	current.AgencyLevel = core.AgencyLevelAggressive
	current.AutonomyLevel = core.AutonomyLevelAskForSensitive
	current.Paused = true
	if agencyDecisionStillAdmitsExecution(current, nil, decision) {
		t.Fatal("re-gate admitted execution while agency is paused")
	}
}
