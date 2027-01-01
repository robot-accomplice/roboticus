package agent

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The measured defect: http_fetch returned 256 KiB of raw HTML -- ~64k tokens, twice a 32k local
// window -- straight into context, ten times for the same URL. The only protection that existed was
// gated on a hardcoded `toolName == readPageToolName`, so the 33x-worse offender walked through.
func TestToolResultBudget_BoundsTheRealHttpFetchPayload(t *testing.T) {
	const actual = 261685 // bytes, from the recorded gate session
	bounded, overflow := BoundToolResult(strings.Repeat("x", actual), 0)

	if len(bounded) != core.DefaultToolResultContextBytes {
		t.Errorf("kept %d bytes, want the auto budget of %d", len(bounded), core.DefaultToolResultContextBytes)
	}
	if len(bounded)+len(overflow) != actual {
		t.Errorf("content was LOST: %d + %d != %d", len(bounded), len(overflow), actual)
	}
	t.Logf("256 KiB result -> %d bytes in context, %d parked", len(bounded), len(overflow))
}

// Nothing may be destroyed. Truncating and saying nothing would make the framework lie by omission
// about what the agent has seen, and an agent that does not know content was withheld cannot ask
// for it -- it re-runs the tool, which is the 10x re-fetch this exists to stop.
func TestToolResultBudget_NeverLosesContent(t *testing.T) {
	for _, size := range []int{1, 100, core.DefaultToolResultContextBytes - 1, core.DefaultToolResultContextBytes,
		core.DefaultToolResultContextBytes + 1, 300000} {
		in := strings.Repeat("a", size)
		bounded, overflow := BoundToolResult(in, 0)
		if bounded+overflow != in {
			t.Errorf("size %d: bounded+overflow does not reconstruct the input", size)
		}
	}
}

// A result within budget is returned untouched, so the common case costs nothing and no notice
// clutters a normal tool response.
func TestToolResultBudget_LeavesNormalResultsAlone(t *testing.T) {
	in := strings.Repeat("a", 4096) // a typical read_page result
	bounded, overflow := BoundToolResult(in, 0)
	if overflow != "" || bounded != in {
		t.Errorf("an in-budget result must pass through untouched (overflow=%d bytes)", len(overflow))
	}
}

// The HEAD is kept, not the tail: every tool observed doing this leads with its grounding (a fetch
// leads with "Source URL / HTTP status"). Keeping the tail would discard the part that says what
// the content even is.
func TestToolResultBudget_KeepsTheGroundingHead(t *testing.T) {
	head := "Source URL: https://example.com/x\nHTTP 200 OK\n\n"
	bounded, _ := BoundToolResult(head+strings.Repeat("z", 300000), 0)
	if !strings.HasPrefix(bounded, head) {
		t.Errorf("the grounding head was not preserved; got %q", bounded[:60])
	}
}

// A truncated multi-byte character is mojibake in the prompt and undefined behaviour in the
// tokenizer. The cut must land on a rune boundary.
func TestToolResultBudget_NeverSplitsARune(t *testing.T) {
	// Every rune is 3 bytes, so a naive byte cut lands mid-rune for most budgets.
	in := strings.Repeat("世", 4000)
	for _, budget := range []int{100, 101, 102, 103, 1000, 5000} {
		bounded, overflow := BoundToolResult(in, budget)
		if len(bounded) > budget {
			t.Errorf("budget %d: kept %d bytes", budget, len(bounded))
		}
		if !isValidUTF8(bounded) || !isValidUTF8(overflow) {
			t.Errorf("budget %d: cut split a rune", budget)
		}
		if bounded+overflow != in {
			t.Errorf("budget %d: rune-safe cut lost content", budget)
		}
	}
}

func isValidUTF8(s string) bool {
	for _, r := range s {
		if r == '�' {
			return false
		}
	}
	return true
}

// The notice must be ACTIONABLE. Telling the agent only "truncated" leaves it unable to judge
// whether the missing part matters, and with no route to it but re-running the tool -- which
// returns the same oversized result. It must name the tag it can read back by.
func TestToolResultBudget_NoticePointsAtSomethingReal(t *testing.T) {
	notice := ToolOverflowNotice("http_fetch", 16384, 245301, ToolOverflowTag)
	for _, want := range []string{"http_fetch", "16384", "245301", ToolOverflowTag, "scratchpad"} {
		if !strings.Contains(notice, want) {
			t.Errorf("notice must contain %q so the agent can act on it: %s", want, notice)
		}
	}
	if !strings.Contains(notice, "rather than re-running") {
		t.Errorf("the notice must steer AWAY from re-running the tool; that is the behaviour being fixed: %s", notice)
	}
}

// When the overflow could NOT be stored, the notice must say so rather than name a retrieval path
// that does not exist. Pointing at an empty seam is worse than admitting the loss: the agent would
// spend a call discovering the reference is fictional.
func TestToolResultBudget_UnparkedOverflowIsNotGivenAFakeReference(t *testing.T) {
	notice := ToolOverflowNotice("http_fetch", 16384, 245301, "")
	if strings.Contains(notice, "scratchpad") {
		t.Errorf("with nothing parked the notice must not point at the scratchpad: %s", notice)
	}
	if !strings.Contains(notice, "could not be stored") {
		t.Errorf("the notice must state plainly that the remainder is unavailable: %s", notice)
	}
	if !strings.Contains(notice, "Narrow the request") {
		t.Errorf("with no retrieval path the agent needs the one action that helps: %s", notice)
	}
}
