package daemon

import (
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
)

// D3: a write/sensitive candidate is classified, the decision is the only thing
// that survives to the execution path, and the executor's candidate is
// reconstructed from that decision via agencyCandidateFromDecision. The
// reconstructed candidate MUST carry the original risk flags so the executor
// can defensively re-gate from real classification inputs rather than a
// flag-stripped (all-false) reconstruction. Before D3 this was RED: the flags
// were dropped at decision time and could not be restored.
func TestAgencyCandidateFromDecision_RestoresRiskFlags(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	cfg.AutonomyLevel = core.AutonomyLevelNeverAsk
	cfg.AllowedActionClasses = append(cfg.AllowedActionClasses, "send")

	candidate := agency.CandidateAction{
		ID:                  "candidate-sensitive",
		Summary:             "Send a status email with credentials",
		Scope:               "tasks",
		ActionClass:         "send",
		EvidenceRefs:        []string{"draft:status"},
		RequiresWrite:       true,
		ExternalEffect:      true,
		Destructive:         true,
		CredentialSensitive: true,
		Financial:           true,
		PrivacySensitive:    true,
	}

	decision := agency.NewPolicy(cfg).Classify(candidate)

	// Sanity: a sensitive candidate must require confirmation (unchanged behavior).
	if decision.Disposition != agency.DispositionRequiresConfirmation {
		t.Fatalf("disposition = %q, want %q", decision.Disposition, agency.DispositionRequiresConfirmation)
	}

	restored := agencyCandidateFromDecision(decision)
	if !restored.RequiresWrite || !restored.ExternalEffect || !restored.Destructive ||
		!restored.CredentialSensitive || !restored.Financial || !restored.PrivacySensitive {
		t.Fatalf("restored candidate dropped risk flags: %+v", restored)
	}
}
