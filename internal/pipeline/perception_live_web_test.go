package pipeline

import (
	"kopos/internal/pipeline/classify"
	"testing"
)

// liveWebLeaningTurn stands in for the embedder live-web head deciding "this turn
// needs public live data" (KOP-428 B4). Unit tests have no embedder;
// TestTurnLiveWebCalibrationSoak proves the head makes this call on real prompts.
var liveWebLeaningTurn = classify.TurnClassification{Classified: true, LiveWebMargin: classify.TurnLiveWebThreshold + 0.1}

// An abstaining head must never read as live-web: a zero margin is "no signal",
// not "borderline".
func TestLeansLiveWeb_RequiresAClassifiedTurn(t *testing.T) {
	if (classify.TurnClassification{LiveWebMargin: 1}).LeansLiveWeb() {
		t.Fatal("an unclassified turn must not lean live-web")
	}
	if !liveWebLeaningTurn.LeansLiveWeb() {
		t.Fatal("a classified turn above the threshold must lean live-web")
	}
	if (classify.TurnClassification{Classified: true, LiveWebMargin: classify.TurnLiveWebThreshold - 0.01}).LeansLiveWeb() {
		t.Fatal("a margin below the threshold must not lean live-web")
	}
}

// The head decides external-source routing, not a word list: this prompt carries no
// freshness subject or action word, so only the head can route it.
func TestBuildPerceptionClassified_LiveWebHeadDecidesExternalSource(t *testing.T) {
	const prompt = "Any word on whether the Rhine ferries are sailing?"
	syn := SynthesizeTaskStateClassified(prompt, 1, nil, liveWebLeaningTurn)

	leaning := BuildPerceptionClassified(prompt, syn, liveWebLeaningTurn)
	if leaning.SourceOfTruth != SourceExternal || !leaning.FreshnessRequired {
		t.Fatalf("live-web lean: source=%q fresh=%v, want external + fresh", leaning.SourceOfTruth, leaning.FreshnessRequired)
	}
	abstaining := BuildPerceptionClassified(prompt, syn, classify.TurnClassification{})
	if abstaining.SourceOfTruth == SourceExternal || abstaining.FreshnessRequired {
		t.Fatalf("abstaining head: source=%q fresh=%v, want no external routing", abstaining.SourceOfTruth, abstaining.FreshnessRequired)
	}
}

// A literal URL is an unambiguous web-read signal and needs no embedder.
func TestBuildPerceptionClassified_URLIsExternalWithoutTheHead(t *testing.T) {
	const prompt = "Summarize https://example.com/changelog for me"
	syn := SynthesizeTaskStateClassified(prompt, 1, nil, classify.TurnClassification{})
	got := BuildPerceptionClassified(prompt, syn, classify.TurnClassification{})
	if got.SourceOfTruth != SourceExternal || !got.FreshnessRequired {
		t.Fatalf("URL turn: source=%q fresh=%v, want external + fresh", got.SourceOfTruth, got.FreshnessRequired)
	}
}
