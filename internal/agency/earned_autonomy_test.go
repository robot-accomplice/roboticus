package agency

import (
	"testing"

	"roboticus/internal/core"
)

func alwaysAskCfg() core.AgencyConfig {
	cfg := boundsTestConfig()
	cfg.AutonomyLevel = core.AutonomyLevelAlwaysAsk
	return cfg
}

var grantDiagnose = core.AgencyBound{ScenarioID: GrantedScenarioID("diagnose"), ActionClass: "diagnose", Posture: BoundPostureGranted, Source: BoundSourceEarned}

// A grant lets the agent do one kind of task alone, and nothing more: a sensitive task, a
// stricter bound the principal set, and another class still ask.
func TestPolicy_GrantLiftsOnlyAutonomyConfirmation(t *testing.T) {
	pol := NewPolicy(alwaysAskCfg())
	if d := pol.ClassifyWithBounds(readOnlyDiagnosis, nil); d.Disposition != DispositionRequiresConfirmation {
		t.Fatalf("setup: always_ask disposition = %q", d.Disposition)
	}
	if d := pol.ClassifyWithBounds(readOnlyDiagnosis, []core.AgencyBound{grantDiagnose}); d.Disposition != DispositionExecuteAllowed {
		t.Fatalf("granted class = %q, want execute_allowed", d.Disposition)
	}
	flagged := readOnlyDiagnosis
	flagged.PrivacySensitive = true
	if d := pol.ClassifyWithBounds(flagged, []core.AgencyBound{grantDiagnose}); d.Disposition != DispositionRequiresConfirmation {
		t.Fatalf("a grant lifted a sensitive task: %q", d.Disposition)
	}
	confirm := core.AgencyBound{ScenarioID: "background_diagnosis", ActionClass: "diagnose", Posture: BoundPostureConfirm}
	if d := pol.ClassifyWithBounds(readOnlyDiagnosis, []core.AgencyBound{confirm, grantDiagnose}); d.Disposition != DispositionRequiresConfirmation {
		t.Fatalf("a grant overrode the principal's confirm answer: %q", d.Disposition)
	}
	other := readOnlyDiagnosis
	other.ActionClass = "summarize"
	if d := pol.ClassifyWithBounds(other, []core.AgencyBound{grantDiagnose}); d.Disposition != DispositionRequiresConfirmation {
		t.Fatalf("a diagnose grant lifted summarize: %q", d.Disposition)
	}
}

// A confirmation stands in for the confirmation the policy asked for, never for a block.
func TestConfirmedDecisionMayRun_NeverOverridesABlock(t *testing.T) {
	pol := NewPolicy(alwaysAskCfg())
	if ok, why := ConfirmedDecisionMayRun(pol, readOnlyDiagnosis, nil); !ok {
		t.Fatalf("confirmed read-only task refused: %s", why)
	}
	never := []core.AgencyBound{{ScenarioID: "background_diagnosis", ActionClass: "diagnose", Posture: BoundPostureNever}}
	if ok, _ := ConfirmedDecisionMayRun(pol, readOnlyDiagnosis, never); ok {
		t.Fatal("a confirmation ran a task that a never bound blocks")
	}
	noExec := readOnlyDiagnosis
	noExec.ActionClass = ActionClassProposeIdea
	if ok, _ := ConfirmedDecisionMayRun(NewPolicy(boundsTestConfig()), noExec, nil); ok {
		t.Fatal("a confirmation ran a class with no executor")
	}
}

// The agent asks only after enough answers, a high enough share of confirmations, and never
// around the principal's standing never or propose_only answer, an open request, or a grant.
func TestGrantRequestReady_AsksOnlyWhenEarned(t *testing.T) {
	cfg := core.AgencyEarnedAutonomyConfig{Enabled: true, MinDecisions: 10, MinAcceptanceRate: 0.9, WindowDays: 30}
	earned := ClassAnswers{ActionClass: "diagnose", Confirmed: 9, Declined: 1}
	if !GrantRequestReady(cfg, earned, nil, nil) {
		t.Fatal("9 of 10 confirmations did not earn a request")
	}
	cases := map[string]bool{
		"off":          GrantRequestReady(core.AgencyEarnedAutonomyConfig{MinDecisions: 10, MinAcceptanceRate: 0.9}, earned, nil, nil),
		"few answers":  GrantRequestReady(cfg, ClassAnswers{ActionClass: "diagnose", Confirmed: 9}, nil, nil),
		"low rate":     GrantRequestReady(cfg, ClassAnswers{ActionClass: "diagnose", Confirmed: 8, Declined: 2}, nil, nil),
		"open request": GrantRequestReady(cfg, earned, nil, map[string]bool{"diagnose": true}),
		"granted":      GrantRequestReady(cfg, earned, []core.AgencyBound{grantDiagnose}, nil),
		"never answer": GrantRequestReady(cfg, earned, []core.AgencyBound{{ActionClass: "diagnose", Posture: BoundPostureNever}}, nil),
		"no executor":  GrantRequestReady(cfg, ClassAnswers{ActionClass: ActionClassProposeIdea, Confirmed: 10}, nil, nil),
	}
	for name, asked := range cases {
		if asked {
			t.Errorf("%s: the agent asked for a grant", name)
		}
	}
}
