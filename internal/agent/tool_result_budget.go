// tool_result_budget.go bounds what ANY tool result may inject into the model's context.
//
// The framework had exactly one such protection and it was gated on a hardcoded tool name:
// browser_read_page results were compacted because a dozen of them blew the context and killed a
// gate run. Every other tool was unbounded. Measured from a real v1.6.0 gate session, http_fetch
// returned 256 KiB of raw HTML -- roughly 64,000 tokens, 33x the read_page result that earned the
// bespoke fix -- straight into context, and did it TEN times for the same URL. 2.5 MB delivered,
// byte-identical every time. Across those sessions, 77% of all large tool output was content the
// session already had.
//
// That is the shape of the underlying mistake: a fix was built for the tool someone noticed, so the
// far worse offender walked through untouched. This is the general policy that should have existed
// instead, and the read_page compaction remains as a smarter specialization on top of it (it is
// ref-aware; this is not).
//
// Overflow is PARKED, never destroyed. Truncating a result and saying nothing would make the
// framework lie by omission about what the agent has seen, and an agent that does not know content
// was withheld cannot ask for it -- it re-runs the tool, which is exactly the 10x re-fetch this
// exists to stop. The withheld content goes to the task scratchpad and the in-context result
// carries the reference needed to read it back.
package agent

import (
	"context"
	"fmt"
	"unicode/utf8"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// OverflowParker persists tool output too large for context and returns a reference the agent can
// retrieve it by. A narrow port on purpose: the loop needs somewhere to put overflow, not the whole
// memory surface. nil leaves overflow unparked, in which case the result is still bounded but the
// notice says plainly that the remainder is unavailable rather than inventing a retrieval path.
type OverflowParker interface {
	ParkToolOverflow(ctx context.Context, sessionID, toolName, content string) (reference string, err error)
}

// BoundToolResult trims output to the per-result context budget and returns what the model sees
// plus the withheld remainder.
//
// The HEAD is kept rather than the tail: for every tool observed doing this, the front of the
// result carries the grounding (a fetch leads with "Source URL / HTTP status", a page read leads
// with url/title, a listing leads with its most relevant rows). Keeping the tail would discard the
// part that says what the content even IS.
//
// maxBytes <= 0 resolves to the configured auto default. A result at or under budget is returned
// untouched with no overflow, so the common case costs nothing.
func BoundToolResult(output string, maxBytes int) (bounded, overflow string) {
	if maxBytes <= 0 {
		maxBytes = core.DefaultToolResultContextBytes
	}
	if len(output) <= maxBytes {
		return output, ""
	}
	cut := maxBytes
	// Never split a rune: a truncated multi-byte character is mojibake in the prompt, and the
	// tokenizer's handling of a lone continuation byte is nobody's idea of a defined behaviour.
	for cut > 0 && !utf8.RuneStart(output[cut]) {
		cut--
	}
	return output[:cut], output[cut:]
}

// ToolResultTokenBudget is the one place a per-result budget in tokens is decided. An explicit
// configured value wins; otherwise a fixed share of the model's real window; otherwise, when the
// window is unknown, the named fallback sized for the smallest supported window.
func ToolResultTokenBudget(configured, window int) int {
	switch {
	case configured > 0:
		return configured
	case window > 0:
		return max(1, window/core.ToolResultWindowShareDivisor)
	default:
		return core.DefaultToolResultContextTokens
	}
}

// BoundToolResultToTokens is BoundToolResult with the budget stated in tokens. The byte cut is the
// output's own bytes-per-token ratio times the budget, so dense text (CJK, code) is cut earlier than
// prose, as the model's tokenizer would count it. The cut stays rune-safe.
func BoundToolResultToTokens(output string, budgetTokens int) (bounded, overflow string) {
	tokens := llm.EstimateTokens(output)
	if budgetTokens <= 0 || tokens <= budgetTokens {
		return output, ""
	}
	keep := int(int64(len(output)) * int64(budgetTokens) / int64(tokens))
	return BoundToolResult(output, max(keep, 1))
}

// ToolOverflowNotice is the model-facing statement of what was withheld and how to get it. It is
// deliberately explicit about the byte count: an agent told only "truncated" cannot judge whether
// the missing part matters, while one told it is holding 16 KiB of 256 KiB can.
func ToolOverflowNotice(toolName string, keptBytes, overflowBytes int, reference string) string {
	if reference == "" {
		return fmt.Sprintf(
			"\n\n[%s returned %d bytes; %d are shown and the remainder could not be stored for retrieval. "+
				"Re-running this tool will return the same oversized result. Narrow the request instead.]",
			toolName, keptBytes+overflowBytes, keptBytes)
	}
	return fmt.Sprintf(
		"\n\n[%s returned %d bytes; the first %d are shown. The remaining %d are on the scratchpad under tag %q: "+
			"read them with the scratchpad tool rather than re-running this tool, which would return the same oversized result.]",
		toolName, keptBytes+overflowBytes, keptBytes, overflowBytes, reference)
}

// ToolOverflowTag is the scratchpad tag parked overflow is filed under, so the agent can find it
// with a tag-filtered read instead of scanning the whole pad.
const ToolOverflowTag = "tool-overflow"
