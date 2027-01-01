package tasksynth

import (
	"roboticus/internal/pipeline/classify"
	"testing"
)

// KOP-428 B3: intent comes from the social, action and question heads. No word
// list decides it. Unit tests have no embedder, so each test hands classifyIntent
// the head result it wants; the calibration soaks prove the heads on real prompts.
func TestClassifyIntent_DecidedByHeadsNotWords(t *testing.T) {
	social := classify.TurnClassification{Classified: true, IntentSocialMargin: 0.1}
	action := classify.TurnClassification{Classified: true, IntentActionMargin: 0.1, IntentQuestionMargin: -0.5}
	question := classify.TurnClassification{Classified: true, IntentQuestionMargin: 0.1, IntentActionMargin: -0.5}
	abstain := classify.TurnClassification{Classified: true, IntentActionMargin: -0.5, IntentQuestionMargin: -0.5, IntentSocialMargin: -0.5}

	cases := []struct {
		name   string
		prompt string
		cl     classify.TurnClassification
		want   string
	}{
		// Words that the deleted lists matched must not decide anything.
		{"question word without question head", "what is the plan", abstain, "task"},
		{"question mark without question head", "so we are done?", abstain, "task"},
		{"greeting word without social head", "hello, please list the jobs", abstain, "task"},
		{"task verb without action head, no classification", "deploy it", classify.TurnClassification{}, "task"},
		// The heads decide when they lean.
		{"social head", "yo", social, "conversational"},
		{"question head on a prompt with no question word", "the jobs are healthy", question, "question"},
		{"action head on a prompt with no task verb", "the nightly job, again", action, "task"},
	}
	for _, tc := range cases {
		if got := classifyIntent(tc.prompt, tc.cl); got != tc.want {
			t.Errorf("%s: classifyIntent(%q) = %q, want %q", tc.name, tc.prompt, got, tc.want)
		}
	}
}
