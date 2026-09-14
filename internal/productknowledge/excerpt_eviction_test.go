package productknowledge

import (
	"strings"
	"testing"
)

// The line that ANSWERS the question must survive rendering, however late it sits in the document.
//
// THE DEFECT THIS CLOSES: selection admits by SCORE, rendering walks in DOCUMENT order, and heading
// costs are added at render time having never been counted during selection. So the budget ran out
// mid-render and dropped whatever sat latest in the file -- routinely the highest-scoring row.
//
// Measured before the fix: camera.enabled scored 1102 (an exact identifier inside its own [camera]
// section, top hit of the entire document) at line 690, and the rendered excerpt stopped at 583 of 700
// characters having emitted only [models] rows from around line 180. The answer was selected and then
// evicted by its own neighbours. NINE `.enabled` fields failed the release gate this way, every one of
// them a field whose section sits late in the reference.
//
// "The first line is always emitted" is NOT the same rule and does not cover this: the first line in
// document order is precisely the low-scoring neighbour that does the evicting.
func TestExcerptFor_BestScoringLineSurvivesADocumentOrderRender(t *testing.T) {
	// A document whose ANSWER sits last, preceded by cheaper matches that would exhaust the budget.
	var b strings.Builder
	b.WriteString("## `[models]`: ModelsConfig\n")
	for i := 0; i < 12; i++ {
		b.WriteString("| `routing.thing" + string(rune('a'+i)) + "` | bool | `false` | n/a | mentions enabled in passing. |\n")
	}
	b.WriteString("\n## `[camera]`: CameraConfig\n")
	b.WriteString("| `enabled` | bool | `false` | n/a | Enables runtime camera capture. |\n")

	got := excerptFor(b.String(), "camera.enabled", queryTerms("camera.enabled"), 400)

	if !strings.Contains(got, "Enables runtime camera capture") {
		t.Errorf("the answering row was evicted by earlier, lower-scoring lines:\n%s", got)
	}
	if !strings.Contains(got, "[camera]") {
		t.Errorf("the answering row rendered without its section heading, so the model cannot tell which "+
			"of many identical `enabled` rows it is looking at:\n%s", got)
	}
}

// The budget still binds for everything else: protecting the best hit must not turn the budget off.
func TestExcerptFor_BudgetStillBoundsTheRest(t *testing.T) {
	var b strings.Builder
	b.WriteString("## `[camera]`: CameraConfig\n")
	b.WriteString("| `enabled` | bool | `false` | n/a | Enables runtime camera capture. |\n")
	for i := 0; i < 40; i++ {
		b.WriteString("| `other" + string(rune('a'+i%26)) + "` | bool | `false` | n/a | also mentions camera and enabled. |\n")
	}
	got := excerptFor(b.String(), "camera.enabled", queryTerms("camera.enabled"), 300)
	if len(got) > 700 {
		t.Errorf("excerpt is %d chars against a 300 budget; protecting the best hit must not disable the "+
			"budget for every other line", len(got))
	}
	if !strings.Contains(got, "Enables runtime camera capture") {
		t.Error("the answering row is missing")
	}
}
