package agency

import (
	"testing"

	"roboticus/internal/core"
)

// TestProposeIdeaActionClass_NotDeadlockedByConfigValidation guards against the
// Catch-22 where Policy.Classify blocked propose_idea because it was absent from
// AllowedActionClasses while core.KnownAgencyActionClasses rejected propose_idea
// during config validation.
func TestProposeIdeaActionClass_NotDeadlockedByConfigValidation(t *testing.T) {
	if !core.IsKnownAgencyActionClass(ActionClassProposeIdea) {
		t.Fatalf("core.IsKnownAgencyActionClass(%q) = false, want true", ActionClassProposeIdea)
	}

	cand := CandidateAction{
		ID:           InspirationCandidatePrefix + "idea-1",
		Summary:      "Follow up on stalled task",
		Scope:        "memory",
		ActionClass:  ActionClassProposeIdea,
		EvidenceRefs: []string{"inspiration_ideas:idea-1"},
		Risk:         "low",
	}

	// 1. Outreach enabled admits propose_idea as propose_only even when
	// allowed_action_classes only lists the default read-only classes.
	cfgOutreach := core.AgencyConfig{
		Enabled:              true,
		AgencyLevel:          core.AgencyLevelProactive,
		AutonomyLevel:        core.AutonomyLevelAskForSensitive,
		AllowedScopes:        []string{"memory"},
		AllowedActionClasses: []string{"observe", "summarize", "diagnose"},
		Outreach:             core.AgencyOutreachConfig{Enabled: true},
	}
	dec := NewPolicy(cfgOutreach).Classify(cand)
	if dec.Disposition != DispositionProposeOnly {
		t.Fatalf("outreach-enabled classify = %q (%s), want %q", dec.Disposition, dec.Reason, DispositionProposeOnly)
	}

	// 2. Explicit allowed_action_classes entry also admits propose_idea as propose_only.
	cfgExplicit := cfgOutreach
	cfgExplicit.Outreach.Enabled = false
	cfgExplicit.AllowedActionClasses = []string{"observe", ActionClassProposeIdea}
	dec2 := NewPolicy(cfgExplicit).Classify(cand)
	if dec2.Disposition != DispositionProposeOnly {
		t.Fatalf("explicit-allowed classify = %q (%s), want %q", dec2.Disposition, dec2.Reason, DispositionProposeOnly)
	}

	// 3. Negative control: outreach disabled AND propose_idea omitted remains blocked.
	cfgBlocked := cfgOutreach
	cfgBlocked.Outreach.Enabled = false
	dec3 := NewPolicy(cfgBlocked).Classify(cand)
	if dec3.Disposition != DispositionBlocked {
		t.Fatalf("outreach-disabled + omitted classify = %q (%s), want %q", dec3.Disposition, dec3.Reason, DispositionBlocked)
	}
}
