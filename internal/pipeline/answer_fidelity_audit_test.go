// Code organization: regression tests for the v1.2.0 answer-fidelity audit
// (2026-06-17). The class: the framework must not discard, corrupt, or degrade a
// correct model answer. Each test locks one audit fix.
package pipeline

import (
	"strings"
	"testing"
)

// B2: a substantial, structured synthesis that paraphrases the evidence must NOT
// be flagged "evidence not used" by the literal-marker grounding check — that
// false-positive overwrote a correct 3285-char sitrep with `From <url>: <url>`.
func TestAnswerFidelity_GroundingExemptsSubstantialSynthesis(t *testing.T) {
	long := strings.Repeat("This is a synthesized geopolitical sitrep paragraph that paraphrases the gathered evidence without quoting a raw marker. ", 8)
	if !webReadAnswerIsSubstantialSynthesis(long) {
		t.Fatalf("a long multi-sentence synthesis must be treated as substantial; len=%d", len(long))
	}
	for _, thin := range []string{
		"It is 72F and sunny.",
		"From https://example.com: generic",
		"",
	} {
		if webReadAnswerIsSubstantialSynthesis(thin) {
			t.Fatalf("a thin answer must NOT be exempted: %q", thin)
		}
	}
}

// C2: a bare URL or browser/transport noise must never be selected as the
// web-evidence summary — that summary became both the false-positive marker and
// the degenerate `From <url>: <url>` recovery payload.
func TestAnswerFidelity_FirstWebEvidenceSummarySkipsNoise(t *testing.T) {
	output := "Source URL: https://feeds.bbci.co.uk/news/world/rss.xml\nHTTP 200 OK\n" +
		"https://www.bbc.co.uk/news/world\n" +
		"- generic [ref=e2]: link\n" +
		"Israel and Hezbollah trade fire across the Lebanon border as a fragile truce frays."
	line := firstWebEvidenceSummaryLine(output)
	for _, noise := range []string{"[ref=e", "http://", "https://"} {
		if strings.Contains(line, noise) {
			t.Fatalf("summary surfaced noise %q: %q", noise, line)
		}
	}
	if !strings.Contains(line, "Israel") {
		t.Fatalf("expected the real headline as summary, got %q", line)
	}
}

// B3: the inspection-listing recovery must emit ALL observed entries, not the
// first two — it once dropped information the model had correctly reported.
func TestAnswerFidelity_InspectionListingEmitsAllEntries(t *testing.T) {
	entries := []string{"alpha.md", "beta.md", "gamma.md", "delta.md"}
	out := formatInspectionListingOutcome(entries, &GuardContext{InspectionRoots: []string{"/vault"}})
	for _, e := range entries {
		if !strings.Contains(out, e) {
			t.Fatalf("listing dropped entry %q: %q", e, out)
		}
	}
}
