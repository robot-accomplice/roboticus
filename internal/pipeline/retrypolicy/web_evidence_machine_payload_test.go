package retrypolicy

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/pipeline/guards"
)

// realBrowserReadPageOutput is a verbatim prefix of what browser_read_page actually returned on a
// live daemon (captured from the tool_calls ledger, 2026-07-25), truncated exactly as it was when
// it reached the user. One line of JSON, and truncated mid-token: both properties matter, because
// the first repair attempt required PARSEABLE JSON and this is not parseable, so it would have
// passed its own test while still shipping the defect.
const realBrowserReadPageOutput = `{"result":{"type":"object","value":{"url":"https://www.example-target.test/en/","title":"site search on example-target.test","elements":[{"name":"Skip to content","ref":"e0","role":"","tag":"but...`

func webEvidenceContext(toolName, output string) *guards.GuardContext {
	return &guards.GuardContext{
		UserPrompt:             "Find me a listing on example-target.test",
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		SelectedToolNames:      []string{toolName},
		ToolResults:            []guards.ToolResultEntry{{ToolName: toolName, Output: output}},
	}
}

// A structured browser reader's result envelope is never surfaced as a user-facing answer, and when
// it is the only evidence available the projection declines outright.
//
// WHY THIS MATTERS: this is not a cosmetic leak. On a real run the web-read recovery path projected
// this payload as the turn's FINAL ANSWER, discarding a correct model response the agent had already
// produced. That inverts the framework's core obligation, which is to preserve the model's answer
// rather than replace a good one with protocol markup (architecture_rules.md 7.2: "tool-call
// protocol markup are framework artifacts, not user content").
//
// Declining is the whole repair. The recovery path only ever REPLACES the model's answer, so a
// projector that refuses to speak leaves the model's own words standing, which is the outcome the
// user should have had. parseWebReadEvidence is key/value oriented and reads nothing out of a JSON
// envelope, so there is no typed url or title to fall back to and no answer worth projecting.
func TestWebReadEvidence_BrowserEnvelopeNeverBecomesTheAnswer(t *testing.T) {
	for _, tool := range []string{"browser_read_page", "browser_navigate"} {
		evidence, ok := latestSuccessfulWebReadEvidence(webEvidenceContext(tool, realBrowserReadPageOutput))
		if ok && strings.HasPrefix(strings.TrimSpace(evidence.Summary), "{") {
			t.Errorf("%s: surfaced the raw result envelope as the evidence summary: %q", tool, evidence.Summary)
		}
		if ok {
			t.Errorf("%s: projected an answer from nothing but a machine envelope (summary=%q url=%q title=%q); "+
				"it must decline so the model's own answer survives", tool, evidence.Summary, evidence.URL, evidence.Title)
		}
	}
}

// The scope boundary, stated as a test so it cannot be widened by accident.
//
// A fetcher returns a response BODY, and a small JSON body is frequently the very thing the user
// asked for (a price, a rate). TestWebReadOutcomeForGuardExhaustion_DoesNotAttributeBodyScrapedURL
// pins that behaviour. An earlier version of this fix rejected every line that opened with a brace
// and broke it, which would have been a regression in answer fidelity in the opposite direction.
func TestWebReadEvidence_FetcherJSONBodyIsStillSurfaced(t *testing.T) {
	ctx := webEvidenceContext("ghola", "HTTP/1.1 200 OK\nContent-Type: application/json\n\n{\"ethereum\":{\"usd\":1995.89}}")
	evidence, ok := latestSuccessfulWebReadEvidence(ctx)
	if !ok {
		t.Fatal("expected evidence from a successful fetch")
	}
	if !strings.Contains(evidence.Summary, "1995.89") {
		t.Errorf("a fetcher's JSON body carries the answer and must still surface it; got %q", evidence.Summary)
	}
}

// The exact shape that ended a live turn: read_page's TEXT form. It is not JSON, so the first fix
// (which keyed on a leading brace) let it through, and webReadOutcomeFromEvidence turned it into a
// FINAL answer - cutting off a run that had already reached a example-target.test results page.
func TestWebReadEvidence_ReadPageTextDumpNeverBecomesTheAnswer(t *testing.T) {
	dump := "url: https://www.example-target.test/en/\n" +
		"title: search on example-target.test, a listings portal\n" +
		"150 interactive elements, most decision-relevant first:\n" +
		"e20 combobox/text \"Title or keyword\""
	evidence, ok := latestSuccessfulWebReadEvidence(webEvidenceContext("browser_read_page", dump))
	if ok && strings.Contains(evidence.Summary, "interactive elements") {
		t.Errorf("the page dump became the evidence summary and would be returned as the answer: %q", evidence.Summary)
	}
}

// A navigate/click narration ("Clicked ref e23 -> now at ...") is the framework describing its own
// action, never an answer to the user's question.
func TestWebReadEvidence_ActionNarrationNeverBecomesTheAnswer(t *testing.T) {
	narration := "Clicked ref e23 (button \"Search\" at 1036,353) -> now at https://www.example-target.test/en/listings/"
	evidence, ok := latestSuccessfulWebReadEvidence(webEvidenceContext("browser_navigate", narration))
	if ok && strings.Contains(evidence.Summary, "Clicked ref") {
		t.Errorf("action narration became the evidence summary: %q", evidence.Summary)
	}
}
