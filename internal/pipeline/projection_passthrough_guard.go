// Code organization: part of package pipeline. The single invariant every deterministic
// tool-evidence projection must satisfy before it may replace the model's answer.
package pipeline

import (
	"fmt"
	"kopos/internal/pipeline/guards"
	"strings"
)

// webEvidenceAttributionPrefix is the single definition of how the web-read projector attributes an
// answer to its source, used BOTH to render it and to strip it back off.
//
// It was a literal in two files: rendered in the recovery projector and matched again in the guard
// below. That coupling is the reason the guard has to exist at all - a projection that laundered a
// passthrough behind its own prefix - so leaving the shape duplicated would let one side drift from
// the other silently.
const webEvidenceAttributionPrefix = "From"

// FormatWebEvidenceAttribution renders a projected answer attributed to the source it came from.
func FormatWebEvidenceAttribution(url, summary string) string {
	return fmt.Sprintf("%s %s: %s", webEvidenceAttributionPrefix, url, summary)
}

// projectionPassthroughMinLen is the length above which a projection that appears verbatim inside a
// tool's output is treated as a passthrough rather than a coincidence. Short answers legitimately
// echo their evidence: a count projection answers "7", a value projection answers "1995.89", and
// both appear verbatim in the tool output they were derived from. A long span reproduced exactly is
// not derivation, it is a copy.
const projectionPassthroughMinLen = 40

// projectionIsRawToolOutput reports whether a projected answer is simply a slice of raw tool output.
//
// Every projector in this package exists, in its own words, to emit a typed answer "instead of
// leaking raw tool output". Each one nevertheless shipped that leak, because each derives its answer
// by scraping the tool output and can therefore hand back a span of it unchanged:
//
//   - a browser result envelope, once as JSON and once as read_page's text form
//     ("url: ... title: ... N interactive elements ... e20 combobox");
//   - the framework's own action narration ("Clicked ref e23 -> now at ...");
//   - a directory listing including a .DS_Store binary blob;
//   - a file's contents, verbatim.
//
// Those were fixed one projector and one payload shape at a time, and a new shape defeated each fix:
// a check keyed on JSON missed the text form, a check keyed on a leading brace broke a legitimate
// JSON-value answer. Shape is not the invariant. DERIVATION is: a projection earns the right to
// replace the model's answer by producing something the tool output did not already say.
//
// So this is applied once at each sink rather than inside each projector, and it holds for output
// shapes nobody has enumerated - including ones no tool emits yet.
func projectionIsRawToolOutput(projected string, ctx *guards.GuardContext) bool {
	candidate := strings.TrimSpace(projected)
	if candidate == "" || ctx == nil {
		return false
	}
	// The web-read projector attributes its evidence to a source. Judge what FOLLOWS that
	// attribution, or a passthrough would be laundered by the prefix the projector itself added.
	if _, after, ok := strings.Cut(candidate, ": "); ok && strings.HasPrefix(candidate, webEvidenceAttributionPrefix+" ") {
		if trimmed := strings.TrimSpace(after); trimmed != "" {
			candidate = trimmed
		}
	}
	if len(candidate) < projectionPassthroughMinLen {
		return false
	}
	for _, tr := range ctx.ToolResults {
		out := tr.Output
		if len(out) < projectionPassthroughMinLen {
			continue
		}
		if strings.Contains(out, candidate) {
			return true
		}
		// The projector truncates long evidence with an ellipsis; compare the surviving head so a
		// truncated copy is still recognised as a copy.
		if head, _, ok := strings.Cut(candidate, "..."); ok {
			if h := strings.TrimSpace(head); len(h) >= projectionPassthroughMinLen && strings.Contains(out, h) {
				return true
			}
		}
	}
	return false
}
