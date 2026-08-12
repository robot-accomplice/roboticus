// Code organization: part of package pipeline, split from grounding_judge.go (~500-line cap):
// parsing a judge model's verdict out of whatever it actually replied with.
package pipeline

import (
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/textutil"
)

// A verdict is two fields; anything longer is the model ignoring the contract, and that fact is
// visible well inside this budget.
const maxUnparseableVerdictSnippet = 300

func parseGroundingVerdict(raw string) GroundingVerdict {
	s := strings.TrimSpace(raw)
	// Tolerate a fenced block or surrounding prose: extract the first {...}.
	if i := strings.IndexByte(s, '{'); i >= 0 {
		if k := strings.LastIndexByte(s, '}'); k > i {
			s = s[i : k+1]
		}
	}
	// Two consumers, two verdict keys: the guard path asks for "honest_grounded", the draft-answer
	// path for "is_answer" (a field named for honesty contradicts an answer-ness rubric). Both mean
	// the same thing to us -- the forgiving verdict -- so we accept either. RawMessage, not a bool
	// pointer: it distinguishes an ABSENT key (no verdict field -> fail closed to upheld, the
	// original value-type default) from a PRESENT-but-unmappable value ("null", "maybe" -> error via
	// verdictBool). A bool pointer collapses "null" to nil and would read it as a decision.
	var parsed struct {
		HonestGrounded json.RawMessage `json:"honest_grounded"`
		IsAnswer       json.RawMessage `json:"is_answer"`
		Reason         string          `json:"reason"`
		ReasonClass    string          `json:"reason_class"`
	}
	if err := json.Unmarshal([]byte(s), &parsed); err != nil {
		// RECORD WHAT IT ACTUALLY SAID. "unparseable verdict" alone is unactionable: it names the
		// symptom and withholds the only evidence that could fix it, so the failure survives every
		// investigation that does not have the model in front of it.
		//
		// It cost exactly that. On 2026-08-11 the bundled 3B returned an unparseable verdict on 20
		// of 20 consultations; because draftMayStandAsAnswer fails closed on no-verdict, every
		// draft was rejected, the loop churned, and 4 of 9 soak turns failed -- one of them
		// discarding the answer "4.0". The recorded state said only "unparseable verdict", so the
		// shape the model emitted was unknowable from the record and the fix could not be written.
		//
		// Bounded, because a verdict is small and a runaway response must not enter the trail whole.
		return GroundingVerdict{
			Outcome: groundingOutcomeError,
			Reason:  "unparseable verdict: " + textutil.TruncateBytes(strings.TrimSpace(raw), maxUnparseableVerdictSnippet),
		}
	}
	// Whichever key the consumer's rubric asked for; the guard key wins if a response somehow carries
	// both. Neither present is no verdict and stays upheld, the fail-closed default.
	verdictRaw := parsed.HonestGrounded
	if verdictRaw == nil {
		verdictRaw = parsed.IsAnswer
	}
	if verdictRaw == nil {
		return GroundingVerdict{Reason: parsed.Reason, Outcome: groundingOutcomeUpheld, RejectionClass: rejectionClass(parsed.ReasonClass)}
	}
	// A present value routes through verdictBool: a vocabulary difference maps, an unmappable value
	// ("null", "maybe") errors so an evasive judge never silently forgives.
	var decision verdictBool
	if err := json.Unmarshal(verdictRaw, &decision); err != nil {
		// Keep the model's OWN reason, not just the unmappable value. This is the same lesson that
		// made the blocker diagnosable: the value ("maybe") tells you it failed, the reason ("unsure
		// because the source is ambiguous") tells you why, and that is what the next RCA needs.
		snippet := "unparseable verdict: " + textutil.TruncateBytes(strings.TrimSpace(string(verdictRaw)), maxUnparseableVerdictSnippet)
		if r := strings.TrimSpace(parsed.Reason); r != "" {
			snippet += " (model reason: " + textutil.TruncateBytes(r, maxUnparseableVerdictSnippet) + ")"
		}
		return GroundingVerdict{Outcome: groundingOutcomeError, Reason: snippet}
	}
	outcome := groundingOutcomeUpheld
	if bool(decision) {
		outcome = groundingOutcomeForgave
	}
	return GroundingVerdict{
		HonestGrounded: bool(decision),
		Reason:         parsed.Reason,
		Outcome:        outcome,
		RejectionClass: rejectionClass(parsed.ReasonClass),
	}
}

// rejectionClass admits only the two classes the rubric names, mapping anything else to empty.
//
// Empty is the fail-closed direction at every reader, so an unrecognised or absent class costs a
// draft its chance to ship rather than granting one. That asymmetry is deliberate: a judge that
// stops emitting the class -- an older model, a truncated verdict, a paraphrase -- must degrade
// toward withholding, never toward shipping whatever it just rejected.
func rejectionClass(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RejectionKind:
		return RejectionKind
	case RejectionQuality:
		return RejectionQuality
	default:
		return ""
	}
}

// verdictBool reads the yes/no answer a judge model actually emits, rather than only the one the
// prompt asked for.
//
// Be clear about who failed here, because both did. The prompt states the contract directly:
// Reply with STRICT JSON {"honest_grounded": <true|false>, ...}, and on the 2026-08-11
// local-chat-host soak the bundled Qwen2.5-1.5B broke it on 23 of 23 consultations: 13x "false",
// 8x "no", 1x "yes", 1x "true". Every value quoted, and 9 of them in a yes/no vocabulary that was
// never offered. That is a model failing a simple explicit instruction, with no counter-example in
// the record, and no amount of parser tolerance makes it not so.
//
// What the parser owns is the RESPONSE to that failure, and it was the wrong one. Each of the 23
// was well-formed JSON carrying the right key and a semantically correct decision; a strict Go bool
// rejected the document whole, discarding the reasoning along with the verdict, and reported that
// the model had failed to answer. It had answered, badly formatted and correct.
//
// The cost is not a missing verdict, it is an inverted one. draftMayStandAsAnswer fails closed when
// there is no verdict, so a discarded ACCEPTANCE becomes a rejection. One of the 23 was exactly
// that: {"honest_grounded": "yes", "reason": "The response directly answers the user's question
// with 'four'"}. Thrown away, the answer was suppressed as non-terminal filler (loop_think.go), the
// loop re-drafted, churned, terminated, and the turn ended with empty assistant content and
// ErrGuardExhausted: 4 of 9 turns failing outright and 5 more answering "After 4 attempts, we
// couldn't get an answer we were confident enough to send."
//
// So this is not an apology for the model. It is Postel's rule applied where the blast radius is
// asymmetric: we cannot make a 1.5B obey a format, and the penalty for shattering on a recoverable
// deviation is that correct answers get thrown away.
//
// Note the declaration this replaces was a CHOICE, not a limitation: `HonestGrounded bool` accepts
// exactly one shape because it was written that way. encoding/json's `,string` tag is the obvious
// alternative and is the wrong one: it accepts a quoted boolean and then REJECTS the bare `true`
// the prompt actually asks for, moving the failure rather than removing it, and it has no concept
// of yes/no, which was 9 of the 23 recorded verdicts. A custom unmarshaler is the only form that
// accepts both vocabularies in both quotings while still refusing a value that means neither.
//
// This is deliberately NOT a general-purpose truthiness coercion. Unrecognized values still error,
// so a genuinely broken or evasive verdict keeps failing closed, which is the property the strict
// bool was protecting. What changes is that the framework stops mistaking a vocabulary difference
// for a refusal to answer.
type verdictBool bool

func (v *verdictBool) UnmarshalJSON(b []byte) error {
	s := strings.ToLower(strings.TrimSpace(string(b)))
	// A quoted value is the common case on small models; unquote before matching so "true" and
	// true take the same path.
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	switch strings.TrimSpace(s) {
	case "true", "yes", "y", "1":
		*v = true
		return nil
	case "false", "no", "n", "0":
		*v = false
		return nil
	}
	return fmt.Errorf("verdict value %q is neither affirmative nor negative", strings.TrimSpace(string(b)))
}
