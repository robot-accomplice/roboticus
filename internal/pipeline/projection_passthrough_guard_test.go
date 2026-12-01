package pipeline

import (
	"kopos/internal/pipeline/guards"
	"strings"
	"testing"
)

// The payloads below are verbatim from the tool_calls ledger of live runs that shipped them to the
// user as final answers. Each defeated a previous fix, which is why they are pinned here as data
// rather than described in prose.
const (
	leakedReadPageJSON = `{"result":{"type":"object","value":{"url":"https://www.example-target.test/en/","title":"site search on example-target.test","elements":[{"name":"Skip to content","ref":"e0","role":"","tag":"but...`

	leakedReadPageText = "url: https://www.example-target.test/en/listings/?location=geneva&term=solutions%20architect\n" +
		"title: 18 Example Term listings in Geneva - example-target.test\n" +
		"132 interactive elements, most decision-relevant first:\n" +
		"e22 combobox/text \"Title or keyword\""

	leakedActionNarration = "Clicked ref e23 (button \"Search\" at 1036,353) -> now at " +
		"https://www.example-target.test/en/listings/?location=geneva&term=solutions%20architect"

	leakedFileContents = "# Personal Details\n\n- **Home city:** Springfield\n" +
		"- **Project codename:** Bluefin Lantern\n- **Climbing gym locker number:** 1187"
)

func guardCtxWith(toolName, output string) *guards.GuardContext {
	return &guards.GuardContext{ToolResults: []guards.ToolResultEntry{{ToolName: toolName, Output: output}}}
}

// A projection earns the right to replace the model's answer by producing something the tool output
// did not already say. Anything reproduced verbatim is a passthrough, whatever its shape.
//
// WHY THIS MATTERS: these projections do not merely decorate an answer, they REPLACE it and end the
// turn. A live run that had already searched example-target.test and reached a results page of 18 listings was
// cut off at react turn 11 and handed back "From <url>: 132 interactive elements". The model's work
// was discarded by the framework, which is the inversion this repo treats as its worst failure.
func TestProjectionIsRawToolOutput_CatchesEveryLeakedShape(t *testing.T) {
	cases := map[string]struct{ tool, output, projected string }{
		"read_page JSON envelope": {
			"browser_read_page", leakedReadPageJSON, leakedReadPageJSON},
		"read_page text dump": {
			"browser_read_page", leakedReadPageText,
			"From https://www.example-target.test/en/listings/: 132 interactive elements, most decision-relevant first:"},
		"framework action narration": {
			"browser_navigate", leakedActionNarration, leakedActionNarration},
		"verbatim file contents": {
			"read_file", leakedFileContents, leakedFileContents},
		"truncated copy": {
			"browser_read_page", leakedReadPageText,
			"url: https://www.example-target.test/en/listings/?location=geneva&term=solutions%20architect..."},
	}
	for name, c := range cases {
		if !projectionIsRawToolOutput(c.projected, guardCtxWith(c.tool, c.output)) {
			t.Errorf("%s: a verbatim slice of tool output was accepted as a projected answer: %q", name, c.projected)
		}
	}
}

// The guard must not silence real projections, or it trades a leak for a mute turn. Every case here
// is an answer the projectors legitimately produce: derived, or short enough that echoing its
// evidence is unavoidable.
func TestProjectionIsRawToolOutput_AllowsGenuineProjections(t *testing.T) {
	cases := map[string]struct{ tool, output, projected string }{
		"count answer echoes its evidence": {
			"list_directory", "Proton.md (317 bytes)\nREADME.md (490 bytes)\nsoul.md (4606 bytes)", "3"},
		"price value from a JSON body": {
			"ghola", "HTTP/1.1 200 OK\n\n{\"ethereum\":{\"usd\":1995.89}}", "From https://api.example/price: 1995.89"},
		"synthesised sentence about the page": {
			"browser_read_page", leakedReadPageText,
			"I reached the example-target.test results page, which lists 18 Example Term listings in Geneva."},
		"listing rendered into prose": {
			"list_directory", "Proton.md (317 bytes)\nREADME.md (490 bytes)",
			"The directory holds two markdown files, Proton.md and README.md."},
	}
	for name, c := range cases {
		if projectionIsRawToolOutput(c.projected, guardCtxWith(c.tool, c.output)) {
			t.Errorf("%s: a legitimate projection was rejected as a passthrough: %q", name, c.projected)
		}
	}
}

// A short answer that happens to appear in the evidence is derivation, not copying. Without this the
// guard would reject every count and every scalar value the projectors exist to emit.
func TestProjectionIsRawToolOutput_ShortEchoesAreNotPassthrough(t *testing.T) {
	out := "total 7 files, 3 directories, 1187 entries scanned"
	for _, short := range []string{"7", "1187", "3 directories"} {
		if projectionIsRawToolOutput(short, guardCtxWith("bash", out)) {
			t.Errorf("short echo %q must not count as a passthrough", short)
		}
	}
	long := strings.Repeat("x", projectionPassthroughMinLen) // exactly at the threshold
	if !projectionIsRawToolOutput(long, guardCtxWith("bash", "prefix "+long+" suffix")) {
		t.Errorf("a %d-char verbatim span must count as a passthrough", projectionPassthroughMinLen)
	}
}
