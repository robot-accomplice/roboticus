package pipeline

import "testing"

// TestInternalProtocolGuard_BrowserAccessibilityRefLeak is the regression for the
// v1.2.0 promote soak's geopolitical_sitrep failure (RCA from recorded state): after
// mcp__playwright__browser_navigate + browser_snapshot, the model echoed a raw
// fragment of the Playwright accessibility tree — "From https://www.reuters.com/world:
// generic [ref=e2]:" — into the FINAL answer. The [ref=eN] element refs are
// legitimately in the tool result (the model needs them to click), but must never
// reach the user-facing answer. The internal_protocol guard must catch the leak so the
// turn retries (or, on exhaustion, returns the honest Defect-D blocker) instead of
// shipping the snapshot fragment.
func TestInternalProtocolGuard_BrowserAccessibilityRefLeak(t *testing.T) {
	g := &InternalProtocolGuard{}

	t.Run("snapshot_ref_leak_is_blocked", func(t *testing.T) {
		res := g.Check("From https://www.reuters.com/world: generic [ref=e2]:")
		if res.Passed {
			t.Fatal("a leaked Playwright accessibility ref [ref=e2] must not pass the internal_protocol guard")
		}
		if !res.Retry {
			t.Fatal("a snapshot-ref leak should request a retry")
		}
	})

	t.Run("multi_digit_ref_leak_is_blocked", func(t *testing.T) {
		if g.Check("The page has a heading [ref=e137] and a link [ref=e42].").Passed {
			t.Fatal("multi-digit snapshot refs must be detected as a leak")
		}
	})

	t.Run("clean_answer_passes", func(t *testing.T) {
		if !g.Check("Reuters' world page leads with several developing stories; I can summarize any of them.").Passed {
			t.Fatal("a clean prose answer must pass")
		}
	})

	t.Run("ref_inside_code_fence_is_allowed", func(t *testing.T) {
		fenced := "Here is the raw snapshot I worked from:\n\n```\n- generic [ref=e2]\n```\n\nThe page is Reuters World."
		if !g.Check(fenced).Passed {
			t.Fatal("a snapshot ref shown inside a fenced code block is intentional, not a leak")
		}
	})
}
