package agency

import (
	"testing"

	"roboticus/internal/core"
)

func TestPolicyClassify_DisabledBlocksAgency(t *testing.T) {
	policy := NewPolicy(core.DefaultConfig().Agency)
	decision := policy.Classify(CandidateAction{
		ID:           "candidate-1",
		Summary:      "Review missed scheduler jobs",
		Scope:        "scheduler",
		ActionClass:  "diagnose",
		EvidenceRefs: []string{"cron:morning"},
	})

	if decision.Disposition != DispositionBlocked {
		t.Fatalf("disposition = %q, want %q", decision.Disposition, DispositionBlocked)
	}
	if decision.Reason == "" {
		t.Fatal("blocked decision should explain why")
	}
}

func TestPolicyClassify_AlwaysAskRequiresConfirmation(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelConservative
	cfg.AutonomyLevel = core.AutonomyLevelAlwaysAsk

	decision := NewPolicy(cfg).Classify(CandidateAction{
		ID:           "candidate-2",
		Summary:      "Summarize stale task status",
		Scope:        "tasks",
		ActionClass:  "summarize",
		EvidenceRefs: []string{"task:stale"},
	})

	if decision.Disposition != DispositionRequiresConfirmation {
		t.Fatalf("disposition = %q, want %q", decision.Disposition, DispositionRequiresConfirmation)
	}
}

func TestPolicyClassify_AskForWritesAllowsReadOnlyDiagnostics(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	cfg.AutonomyLevel = core.AutonomyLevelAskForWrites

	decision := NewPolicy(cfg).Classify(CandidateAction{
		ID:           "candidate-3",
		Summary:      "Inspect failed cron evidence",
		Scope:        "scheduler",
		ActionClass:  "diagnose",
		EvidenceRefs: []string{"cron_run:failed"},
	})

	if decision.Disposition != DispositionExecuteAllowed {
		t.Fatalf("disposition = %q, want %q", decision.Disposition, DispositionExecuteAllowed)
	}
}

func TestPolicyClassify_AskForWritesRequiresConfirmationForWrites(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	cfg.AutonomyLevel = core.AutonomyLevelAskForWrites

	decision := NewPolicy(cfg).Classify(CandidateAction{
		ID:            "candidate-4",
		Summary:       "Write a scheduler catch-up note",
		Scope:         "tasks",
		ActionClass:   "summarize",
		EvidenceRefs:  []string{"task:catch-up"},
		RequiresWrite: true,
	})

	if decision.Disposition != DispositionRequiresConfirmation {
		t.Fatalf("disposition = %q, want %q", decision.Disposition, DispositionRequiresConfirmation)
	}
}

func TestPolicyClassify_SensitiveActionRequiresConfirmationEvenAtNeverAsk(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelAggressive
	cfg.AutonomyLevel = core.AutonomyLevelNeverAsk
	cfg.AllowedActionClasses = append(cfg.AllowedActionClasses, "send")

	decision := NewPolicy(cfg).Classify(CandidateAction{
		ID:               "candidate-5",
		Summary:          "Send a status email",
		Scope:            "tasks",
		ActionClass:      "send",
		EvidenceRefs:     []string{"draft:status"},
		ExternalEffect:   true,
		PrivacySensitive: true,
	})

	if decision.Disposition != DispositionRequiresConfirmation {
		t.Fatalf("disposition = %q, want %q", decision.Disposition, DispositionRequiresConfirmation)
	}
}

func TestPolicyClassify_UnknownOrUnevidencedCandidatesCannotExecute(t *testing.T) {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelProactive
	cfg.AutonomyLevel = core.AutonomyLevelAskOnPolicyEscalation

	tests := []CandidateAction{
		{
			ID:          "candidate-6",
			Summary:     "Do something useful",
			Scope:       "memory",
			ActionClass: "observe",
		},
		{
			ID:           "candidate-7",
			Summary:      "Investigate vague issue",
			Scope:        "memory",
			ActionClass:  "observe",
			Risk:         "unknown",
			EvidenceRefs: []string{"memory:recent"},
		},
	}

	for _, candidate := range tests {
		decision := NewPolicy(cfg).Classify(candidate)
		if decision.Disposition != DispositionProposeOnly {
			t.Fatalf("%s disposition = %q, want %q", candidate.ID, decision.Disposition, DispositionProposeOnly)
		}
	}
}
