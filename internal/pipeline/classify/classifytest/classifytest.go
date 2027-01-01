// Package classifytest holds TurnClassification fixtures for unit tests. Unit
// tests have no embedder, so each fixture stands in for one embedder head that
// decides a turn. Each intent margin is cos(turn, head) minus the best competitor,
// so the leaning head is positive and the others negative. The calibration soaks
// in package classify prove that the heads make these calls on real prompts.
//
// Production code must not import this package. It exists so that the pipeline
// and its sub-packages share one copy of each fixture (KOP-441).
package classifytest

import "roboticus/internal/pipeline/classify"

var (
	// SocialLeaning is a turn that the social intent head decides.
	SocialLeaning = classify.TurnClassification{
		Classified: true, IntentSocialMargin: 0.1, IntentActionMargin: -0.1, IntentQuestionMargin: -0.1,
	}
	// QuestionLeaning is a turn that the question intent head decides.
	QuestionLeaning = classify.TurnClassification{
		Classified: true, IntentQuestionMargin: 0.1, IntentActionMargin: -0.1, IntentSocialMargin: -0.1,
	}
	// ActionLeaning is a turn that the action intent head decides.
	ActionLeaning = classify.TurnClassification{
		Classified: true, IntentActionMargin: 0.1, IntentQuestionMargin: -0.1, IntentSocialMargin: -0.1,
	}
	// InspectionLeaning is a turn that the inspection head decides. Tests that pass
	// TurnClassification{} instead prove that the literal path parse alone suffices.
	InspectionLeaning = classify.TurnClassification{Classified: true, InspectionMargin: 0.1}
	// SchedulingLeaning is a turn that the scheduling head decides (KOP-428 B2).
	// No word list decides it.
	SchedulingLeaning = classify.TurnClassification{
		Classified:           true,
		SchedulingMargin:     classify.TurnSchedulingThreshold + 0.1,
		IntentActionMargin:   0.1,
		IntentQuestionMargin: -0.1,
		IntentSocialMargin:   -0.1,
	}
	// LiveWebLeaning is a turn that the live-web head decides: the turn needs
	// public live data (KOP-428 B4).
	LiveWebLeaning = classify.TurnClassification{Classified: true, LiveWebMargin: classify.TurnLiveWebThreshold + 0.1}
)
