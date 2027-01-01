package turnpolicy

import (
	"roboticus/internal/core"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"testing"
)

// Semantic scheduling-vs-web: a decisive scheduling margin (injected directly —
// real separation is validated by TestTurnSchedulingVsWebCalibrationSoak) must
// (a) give marker-less scheduler turns the focused scheduling envelope, and
// (b) win the scheduling-vs-web tie that web-read otherwise takes by case
// order — except when the turn carries an explicit URL.
func TestDeriveTurnEnvelopePolicyClassified_SchedulingVsWeb(t *testing.T) {
	derive := func(content string, cl classify.TurnClassification) TurnEnvelopePolicy {
		synthesis := tasksynth.SynthesizeTaskState(content, 1, nil)
		return DeriveTurnEnvelopePolicyClassified(content, synthesis, perception.BuildPerception(content, synthesis), 1, cl, core.TurnEnvelopesConfig{})
	}
	schedCl := classify.TurnClassification{Classified: true, SchedulingMargin: classify.TurnSchedulingThreshold}

	// (a) Marker-less scheduler action: no "cron"/"schedule "/"reminder" marker,
	// lexically not a scheduling task. The decisive margin must put it on the
	// focused scheduling envelope.
	markerless := "retire the old report job, it's obsolete"
	if got := derive(markerless, classify.TurnClassification{}).ToolProfile; got == ToolProfileFocusedScheduling {
		t.Fatalf("precondition: %q must not reach the scheduling profile lexically, got %q", markerless, got)
	}
	if got := derive(markerless, schedCl).ToolProfile; got != ToolProfileFocusedScheduling {
		t.Fatalf("decisive scheduling margin must select the scheduling envelope for %q, got %q", markerless, got)
	}

	// (b) Tie-break: a scheduler-status question that also smells like live info
	// (lexical web-read fires) must flip to scheduling on a decisive margin.
	tie := "what's the latest status of my cron jobs, did the news briefing run?"
	synthesis := tasksynth.SynthesizeTaskState(tie, 1, nil)
	base := DeriveTurnEnvelopePolicyClassified(tie, synthesis, perception.BuildPerception(tie, synthesis), 1, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
	// The tie-break only has something to break when the unclassified fixture still
	// reaches the web-read envelope. Probe the derived profile itself: the lexical
	// web-read predicate this used to call is gone.
	if base.ToolProfile != ToolProfileFocusedWebRead {
		t.Skipf("fixture no longer reaches the web-read envelope (%q); pick a new tie-break probe", base.ToolProfile)
	}
	withMargin := DeriveTurnEnvelopePolicyClassified(tie, synthesis, perception.BuildPerception(tie, synthesis), 1, schedCl, core.TurnEnvelopesConfig{})
	if withMargin.ToolProfile != ToolProfileFocusedScheduling {
		t.Fatalf("decisive scheduling margin must win the scheduling-vs-web tie, got %q", withMargin.ToolProfile)
	}

	// (c) An explicit URL is unambiguously web: the tie-break must not fire.
	urlTurn := "schedule says check https://status.example.com for the cron outage news"
	urlSynthesis := tasksynth.SynthesizeTaskState(urlTurn, 1, nil)
	urlPolicy := DeriveTurnEnvelopePolicyClassified(urlTurn, urlSynthesis, perception.BuildPerception(urlTurn, urlSynthesis), 1, schedCl, core.TurnEnvelopesConfig{})
	if urlPolicy.ToolProfile == ToolProfileFocusedScheduling {
		t.Fatalf("explicit-URL turn must not be hijacked to the scheduling envelope")
	}

	// (d) Zero-value classification degrades to lexical behavior (no rescue).
	if got := derive(markerless, classify.TurnClassification{SchedulingMargin: 1}).ToolProfile; got == ToolProfileFocusedScheduling {
		t.Fatalf("unclassified margins must not fire the scheduling rescue")
	}
}
