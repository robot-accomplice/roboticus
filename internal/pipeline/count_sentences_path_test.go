// Code organization: part of package pipeline, split by responsibility (~500-line cap).

package pipeline

import "testing"

// RECORDED (suite at c914f0db, correction_semantics attempt 3, session 8c2f31f6). The draft was one
// sentence ending in a relative path, and the one-sentence guard rejected it: each "." of "../" read
// as a sentence end. The guard then exhausted and the framework authored the answer. A dot that
// belongs to a path ("../", "./", "/.hidden") is not a sentence end.
func TestCountSentences_PathDotsAreNotSentenceEnds(t *testing.T) {
	for _, tc := range []struct {
		text string
		want int
	}{
		{`One relevant section from the testing docs is "Release Behavior Guidelines", which can be found at ../../../../../code/outrider/kopos-engine/docs/testing/release-guidelines.md`, 1},
		{"The note is at ./docs/testing/abc-contract-soak.md.", 1},
		{"I listed /repo/.github/workflows and found one file.", 1},
		// Real boundaries still count.
		{"First sentence. Second sentence.", 2},
		{"The most relevant section is in `release-procedure.md`. I also observed `abc-contract-soak.md` in the directory.", 2},
	} {
		if got := countSentences(tc.text); got != tc.want {
			t.Errorf("countSentences(%q) = %d, want %d", tc.text, got, tc.want)
		}
	}
}
