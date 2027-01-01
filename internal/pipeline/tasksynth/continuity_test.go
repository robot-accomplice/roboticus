package tasksynth

import (
	"roboticus/internal/pipeline/classify"
	"strings"
	"testing"
)

// TestContinuityFloorAndHeadAreIndependent pins the floor-plus-extend shape that
// KOP-428 P3 gives the retrieval decision.
//
// Four properties, and the test fails if any one starts to depend on another:
//
//  1. The lexical floor decides on its own. A turn that names the prior thread
//     ("we discussed earlier") retrieves with an UNCLASSIFIED TurnClassification,
//     which is what a missing embedder or a failed embed produces. The head is never
//     a precondition, so an embedder outage keeps today's behaviour exactly.
//  2. The head extends the floor. An elliptical continuation that uses none of the
//     floor's words retrieves only when the head fires.
//  3. The head never vetoes. It cannot turn a floor YES into a NO.
//  4. The head is silent on turn 1. There is no prior thread to retrieve, and the
//     head reads text only, so it cannot know that.
//
// The elliptical turn is chosen so that the head is the DECIDING layer. Most longer
// elliptical turns already retrieve through applied_learning_uncertainty, where the
// head would only change the reason string and the test would pass for the wrong
// reason. "try the other one" is short enough to score no procedural uncertainty.
//
// This test uses fixed classifications, so it states the WIRING, not the threshold.
// TestTurnContinuityCalibrationSoak measures the threshold.
func TestContinuityFloorAndHeadAreIndependent(t *testing.T) {
	const explicit = "Update the note we discussed earlier with today's decisions."
	if !taskNeedsPriorContext(strings.ToLower(explicit)) {
		t.Fatalf("test premise broken: %q must be matched by the lexical floor", explicit)
	}
	const elliptical = "try the other one"
	lower := strings.ToLower(elliptical)
	if taskNeedsPriorContext(lower) || taskNeedsEvidence(lower) || turnCarriesContinuityCue(lower) {
		t.Fatalf("test premise broken: %q must be a lexical-floor miss", elliptical)
	}

	// An elliptical imperative leans ACTION, so the turn reaches the task arm of
	// shouldRetrieveForTurn. Without this the intent classifier reads it as a
	// question, and the question arm retrieves before the head is consulted.
	action := classify.TurnIntentActionThreshold + 0.01
	unclassified := classify.TurnClassification{} // no embedder, or an embed failure
	quiet := classify.TurnClassification{Classified: true, IntentActionMargin: action, ContinuityMargin: classify.TurnContinuityThreshold - 0.01}
	firing := classify.TurnClassification{Classified: true, IntentActionMargin: action, ContinuityMargin: classify.TurnContinuityThreshold + 0.01}

	// 1. Floor alone.
	if got := SynthesizeTaskStateClassified(explicit, 2, nil, unclassified); !got.RetrievalNeeded {
		t.Errorf("the floor must decide retrieval without the head; reason=%q. An embedder outage would otherwise strip prior context from the turns that name it", got.RetrievalReason)
	}
	// 3. The head never vetoes the floor.
	if got := SynthesizeTaskStateClassified(explicit, 2, nil, quiet); !got.RetrievalNeeded {
		t.Errorf("a quiet head must not veto the floor; reason=%q", got.RetrievalReason)
	}

	// 2. The head extends the floor, and only when it fires.
	if got := SynthesizeTaskStateClassified(elliptical, 2, nil, quiet); got.RetrievalNeeded {
		t.Errorf("a floor miss below the cut must not retrieve; reason=%q. A false positive here is the v1.4.1 false capability denial", got.RetrievalReason)
	}
	got := SynthesizeTaskStateClassified(elliptical, 2, nil, firing)
	if !got.RetrievalNeeded {
		t.Errorf("a firing head must extend retrieval to a floor miss; reason=%q", got.RetrievalReason)
	}
	if got.RetrievalReason != "semantic_continuity" {
		t.Errorf("retrieval reason = %q, want semantic_continuity: the two layers must stay separable in the trace", got.RetrievalReason)
	}

	// 4. Silent on turn 1.
	if got := SynthesizeTaskStateClassified(elliptical, 1, nil, firing); got.RetrievalNeeded {
		t.Errorf("the head must not fire on turn 1; reason=%q. There is no prior thread to retrieve", got.RetrievalReason)
	}
}

// TestSessionContinuity_UsesSemanticHeadWhenClassified verifies KOP-24: on
// sessionTurns > 3 with a classified conversational turn, cl.LeansPriorContext()
// decides session continuity instead of the English turnCarriesContinuityCue word list.
func TestSessionContinuity_UsesSemanticHeadWhenClassified(t *testing.T) {
	social := classify.TurnIntentSocialThreshold + 0.05
	firing := classify.TurnClassification{
		Classified:         true,
		IntentSocialMargin: social,
		ContinuityMargin:   classify.TurnContinuityThreshold + 0.01,
	}
	quiet := classify.TurnClassification{
		Classified:         true,
		IntentSocialMargin: social,
		ContinuityMargin:   classify.TurnContinuityThreshold - 0.01,
	}

	// Non-English / elliptical text with no English continuity keywords retrieves when head fires.
	got := SynthesizeTaskStateClassified("und noch eins", 5, nil, firing)
	if !got.RetrievalNeeded || got.RetrievalReason != "semantic_session_continuity" {
		t.Fatalf("expected semantic_session_continuity on turn 5, got RetrievalNeeded=%v reason=%q", got.RetrievalNeeded, got.RetrievalReason)
	}

	// English cue word does NOT trigger retrieval when the turn is classified and head is quiet.
	gotQuiet := SynthesizeTaskStateClassified("previous", 5, nil, quiet)
	if gotQuiet.RetrievalNeeded {
		t.Fatalf("expected quiet classified head not to fall back to English word list, got reason=%q", gotQuiet.RetrievalReason)
	}
}

func TestMemoryBackedActionHead_ExtendsRetrievalOnTurn1(t *testing.T) {
	const paraphrase = "take care of what I noted down for you"
	if taskNeedsPriorContext(strings.ToLower(paraphrase)) || taskNeedsEvidence(strings.ToLower(paraphrase)) {
		t.Fatalf("test premise broken: %q must miss lexical floor", paraphrase)
	}
	action := classify.TurnIntentActionThreshold + 0.01
	firing := classify.TurnClassification{
		Classified:         true,
		IntentActionMargin: action,
		MemoryActionMargin: classify.TurnMemoryActionThreshold + 0.01,
	}
	quiet := classify.TurnClassification{
		Classified:         true,
		IntentActionMargin: action,
		MemoryActionMargin: classify.TurnMemoryActionThreshold - 0.01,
	}

	got := SynthesizeTaskStateClassified(paraphrase, 1, nil, firing)
	if !got.RetrievalNeeded || got.RetrievalReason != "semantic_memory_backed_action" {
		t.Fatalf("expected semantic_memory_backed_action on turn 1, got RetrievalNeeded=%v reason=%q", got.RetrievalNeeded, got.RetrievalReason)
	}
	gotQuiet := SynthesizeTaskStateClassified(paraphrase, 1, nil, quiet)
	if gotQuiet.RetrievalReason == "semantic_memory_backed_action" {
		t.Fatalf("quiet memory-action head must not produce semantic_memory_backed_action")
	}
}

func TestArtifactWriteHead_SuppressesAppliedLearningUncertainty(t *testing.T) {
	const prompt = "put together the quarterly summary and stash it for the engineering leadership team"
	action := classify.TurnIntentActionThreshold + 0.01
	quiet := classify.TurnClassification{
		Classified:          true,
		IntentActionMargin:  action,
		ArtifactWriteMargin: classify.TurnArtifactWriteThreshold - 0.01,
	}
	firing := classify.TurnClassification{
		Classified:          true,
		IntentActionMargin:  action,
		ArtifactWriteMargin: classify.TurnArtifactWriteThreshold + 0.01,
	}

	gotQuiet := SynthesizeTaskStateClassified(prompt, 1, nil, quiet)
	if !gotQuiet.ProceduralUncertainty {
		t.Fatalf("test premise broken: expected procedural uncertainty when artifact-write head is quiet")
	}
	gotFiring := SynthesizeTaskStateClassified(prompt, 1, nil, firing)
	if gotFiring.ProceduralUncertainty {
		t.Fatalf("expected firing artifact-write head to suppress applied-learning procedural uncertainty")
	}
}
