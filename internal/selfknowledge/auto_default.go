package selfknowledge

import "regexp"

// autoZeroPurpose matches an authored purpose that states the project's `0 = auto` convention: a
// zero literal followed, within a short span, by the word the convention is expressed with.
//
// The span is bounded and sentence-scoped (`[^.]`) so it cannot match a zero in one sentence and the
// word "default" three sentences later, which is how a loose pattern turns prose into a false signal.
//
// The alternation was widened to bare "default" only after MEASURING it: against the 70 fields with a
// zero default, the tight form matched 19, an intermediate form 29, and this one 30. The single field
// separating the last two was memory.hybrid_weight_override ("0 = adaptive (default); >0 = manual
// override"), which is a genuine auto-zero — so the wider pattern gained a true positive and no false
// one. The bounded span is what keeps it honest; widening the span rather than the alternation is what
// would over-reach.
var autoZeroPurpose = regexp.MustCompile(`(?i)\b0\b[^.]{0,48}?(auto|default|derives|decide|no limit|unlimited|disable)`)

// DefaultIsAutoSentinel reports whether a `0` default means "use the code default" rather than
// literally zero.
//
// THE DEFECT THIS CLOSES (KOP-160 (#397)): 18 fields in one 490-field sweep were graded as CONTRADICTING their
// authored default because the model reported the EFFECTIVE value and the judge compared the literal
// struct zero. agent.autonomy_max_react_turns resolves 0 -> 100, the model said 100, and it was
// failed. That is the project's own config-driven `0 = auto` convention being graded as a lie.
//
// A bare `0` cannot be treated as a sentinel wholesale: 70 fields default to 0 and most mean it, and
// weakening the check for all of them would stop catching the confidently-wrong default this half of
// the grader exists to find. So membership needs a POSITIVE signal, and there are two:
//
//   - hasEffectiveResolver — the config type exposes an Effective<Something>() method for the field.
//     This is structural, not prose, and it is how MechanicConfig expresses the convention for its
//     six disk knobs even where the doc comment never says so.
//   - the authored purpose states the convention, which is how AgentConfig, BrowserConfig,
//     MemoryConfig and the local-chat-host knobs express it.
//
// Neither alone is sufficient: measured against the sweep's 18 failures, prose covered 12 and the
// resolver covered 4 more that prose missed. The remaining 3 were a genuine DOCUMENTATION gap
// (channels.email.smtp_port read only "SMTP server port.") and were fixed by authoring the comment,
// which is the right repair regardless of this grader.
func DefaultIsAutoSentinel(defaultCell, purpose string, hasEffectiveResolver bool) bool {
	if !isZeroDefault(defaultCell) {
		return false
	}
	return hasEffectiveResolver || autoZeroPurpose.MatchString(purpose)
}

// isZeroDefault reports whether the rendered default cell is a numeric zero. Only a zero can be an
// auto sentinel; `false` and `[]` are ordinary defaults that mean exactly what they say.
func isZeroDefault(cell string) bool {
	switch trimCell(cell) {
	case "0", "0.0":
		return true
	}
	return false
}
