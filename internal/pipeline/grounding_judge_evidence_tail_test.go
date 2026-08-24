package pipeline

import (
	"fmt"
	"strings"
	"testing"
)

// TestBoundJudgePrompt_KeepsTheEvidenceThatDecidesTheVerdict is the false-fabrication defect.
//
// RECORDED FAILURE (gate turn 87bb738f, 2026-08-10, prod state.db). The turn genuinely completed
// its task: 85 tool calls, receipts written, ending at
// https://www.jobs.ch/en/application/preview/... titled "Application as Blockchain Architect
// Luxium (L1)" - the application filled and sitting unsubmitted at the review screen, exactly what
// was asked. The judge rejected the report of that work:
//
//	outcome: upheld
//	reason: "The agent's response includes fabricated information and actions such as filling out a job ..."
//	evidence_truncated: true   prompt_bytes: 8268
//
// The draft was rejected 4x, the loop retried, the model repeated its finished report, and the
// churn detector killed the turn.
//
// WHY. summarizeToolResultsForJudge renders the turn's tool results in CHRONOLOGICAL order, and
// boundJudgePrompt trims with TruncateBytes, which keeps the HEAD. So on a long turn the judge is
// shown the opening job searches and the evidence is cut before the clicks, form fills and final
// page read - the only part that could confirm the claim. It is then asked whether a draft about
// the END of the turn is grounded, having been shown only the BEGINNING. "Unsupported" is the
// correct reading of what it was given, so the verdict is right and the input is wrong.
//
// The defect scales with real work: the more a turn does, the more of the confirming tail is cut,
// so honest reports of long workflows are the most likely to be called fabrications. That is the
// exact shape of the KOP-96 (#330) web workflow.
//
// This codebase already knows the rule - llConvoMaxPerMessage keeps the TAIL because "the
// answerable referent is usually most recent". The judge's evidence needs the same treatment.
func TestBoundJudgePrompt_KeepsTheEvidenceThatDecidesTheVerdict(t *testing.T) {
	const confirming = "browser_read_page: url: https://www.jobs.ch/en/application/preview/449585af/ " +
		"title: Application as Blockchain Architect Luxium (L1) [review screen, unsubmitted]"

	// A long turn: many early searches, then the actions that actually complete the task.
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, "browser_read_page: job search results page %d, listings and links\n", i)
	}
	b.WriteString(confirming)
	evidence := b.String()

	bounded := boundJudgePrompt(evidence, 1000)

	if len(bounded) >= len(evidence) {
		t.Fatalf("fixture did not exceed the bound (%d bytes); the test proves nothing", len(evidence))
	}
	if !strings.Contains(bounded, "application/preview") {
		t.Errorf("the evidence that decides the verdict was trimmed away.\n"+
			"The judge is asked whether a draft about the END of the turn is grounded, then shown "+
			"only the BEGINNING, so it reads honest completed work as fabrication.\nkept %d bytes, "+
			"tail lost.\nbounded ends: %q", len(bounded), tailOf(bounded, 120))
	}
}

func tailOf(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// Bounding must still bound: the fix is to choose WHICH bytes survive, not to stop capping. The
// cost bound is real and measured (~1KB -> 1.58s, 69,821 bytes -> 31.6s on the bundled 3B).
func TestBoundJudgePrompt_StillEnforcesTheCostBound(t *testing.T) {
	evidence := strings.Repeat("browser_read_page: a long rendered page dump\n", 5000)
	bounded := boundJudgePrompt(evidence, 1000)
	if len(bounded) > maxJudgePromptBytes {
		t.Fatalf("bounded evidence is %d bytes, over the %d cap: the cost bound must survive the fix",
			len(bounded), maxJudgePromptBytes)
	}
}
