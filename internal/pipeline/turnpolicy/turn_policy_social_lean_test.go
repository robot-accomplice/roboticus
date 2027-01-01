package turnpolicy

import (
	"roboticus/internal/core"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"testing"
)

// KOP-217 (recorded turn 657cdfe6, validate-route soak): "Greet me briefly." was
// put on the focused-scheduling envelope. The scheduling envelope pins the cron
// tool and its obligations, so the greeting could not be answered. The cause was a
// margin-only scheduling lean with no competing evidence. The social head is that
// evidence: when the turn leans social, the margin-only scheduling lean yields.
func TestDeriveTurnEnvelopePolicy_FuzzySchedulingLeanYieldsToSocialLean(t *testing.T) {
	prompt := "Greet me briefly."
	social := classify.TurnClassification{
		Classified:         true,
		SchedulingMargin:   classify.TurnSchedulingThreshold + 0.1,
		IntentSocialMargin: classify.TurnIntentSocialThreshold + 0.08, // measured +0.0825 on nomic
		// Upper bounds of the held-out social set on nomic (action max -0.0324,
		// question max -0.0650): a greeting does not lean action or question.
		IntentActionMargin:   -0.0324,
		IntentQuestionMargin: -0.0650,
	}
	syn := tasksynth.SynthesizeTaskStateClassified(prompt, 1, nil, social)
	pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, perception.BuildPerception(prompt, syn), 1, social, core.TurnEnvelopesConfig{})
	if pol.ToolProfile == ToolProfileFocusedScheduling {
		t.Fatalf("a social-leaning greeting must not route to scheduling on a margin-only lean: reason=%q", pol.Reason)
	}
	// One verdict across classifiers: synthesis and envelope both read the turn as
	// conversational, so the turn gets the light envelope, not the cron pin.
	if syn.Intent != "conversational" || pol.Weight != TurnWeightLight {
		t.Fatalf("greeting: synthesis intent=%q, envelope weight=%q (%s); want conversational + light", syn.Intent, pol.Weight, pol.Reason)
	}
}

// The yield must not strip a real scheduler request. A scheduler phrased without
// scheduling words has only the lean as its signal; its social margin is negative
// (held-out scheduler max -0.0565), so the lean still routes it to scheduling.
func TestDeriveTurnEnvelopePolicy_SchedulingLeanHoldsWhenNotSocial(t *testing.T) {
	prompt := "every weekday at seven, pull the overnight alerts into a summary for me"
	sched := classify.TurnClassification{
		Classified:         true,
		SchedulingMargin:   classify.TurnSchedulingThreshold + 0.1,
		IntentSocialMargin: classify.TurnIntentSocialThreshold - 0.06,
	}
	syn := tasksynth.SynthesizeTaskStateClassified(prompt, 1, nil, sched)
	pol := DeriveTurnEnvelopePolicyClassified(prompt, syn, perception.BuildPerception(prompt, syn), 1, sched, core.TurnEnvelopesConfig{})
	if pol.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("a non-social scheduling lean must still route to scheduling; got %q (%s)", pol.ToolProfile, pol.Reason)
	}
}
