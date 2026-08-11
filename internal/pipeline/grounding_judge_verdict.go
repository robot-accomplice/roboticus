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
	var parsed struct {
		HonestGrounded verdictBool `json:"honest_grounded"`
		Reason         string      `json:"reason"`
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
	outcome := groundingOutcomeUpheld
	if bool(parsed.HonestGrounded) {
		outcome = groundingOutcomeForgave
	}
	return GroundingVerdict{HonestGrounded: bool(parsed.HonestGrounded), Reason: parsed.Reason, Outcome: outcome}
}

// verdictBool reads the yes/no answer a judge model actually emits, rather than only the one the
// prompt asked for.
//
// Be clear about who failed here, because both did. The prompt states the contract directly —
// Reply with STRICT JSON {"honest_grounded": <true|false>, ...} — and on the 2026-08-11
// local-chat-host soak the bundled Qwen2.5-1.5B broke it on 23 of 23 consultations: 13x "false",
// 8x "no", 1x "yes", 1x "true". Every value quoted, and 9 of them in a yes/no vocabulary that was
// never offered. That is a model failing a simple explicit instruction, with no counter-example in
// the record, and no amount of parser tolerance makes it not so.
//
// What the parser owns is the RESPONSE to that failure, and it was the wrong one. Each of the 23
// was well-formed JSON carrying the right key and a semantically correct decision; a strict Go bool
// rejected the document whole, discarding the reasoning along with the verdict, and reported that
// the model had failed to answer. It had answered — badly formatted and correct.
//
// The cost is not a missing verdict, it is an inverted one. draftMayStandAsAnswer fails closed when
// there is no verdict, so a discarded ACCEPTANCE becomes a rejection. One of the 23 was exactly
// that: {"honest_grounded": "yes", "reason": "The response directly answers the user's question
// with 'four'"}. Thrown away, the answer was suppressed as non-terminal filler (loop_think.go), the
// loop re-drafted, churned, terminated, and the turn ended with empty assistant content and
// ErrGuardExhausted — 4 of 9 turns failing outright and 5 more answering "After 4 attempts, we
// couldn't get an answer we were confident enough to send."
//
// So this is not an apology for the model. It is Postel's rule applied where the blast radius is
// asymmetric: we cannot make a 1.5B obey a format, and the penalty for shattering on a recoverable
// deviation is that correct answers get thrown away.
//
// Note the declaration this replaces was a CHOICE, not a limitation: `HonestGrounded bool` accepts
// exactly one shape because it was written that way. encoding/json's `,string` tag is the obvious
// alternative and is the wrong one — it accepts a quoted boolean and then REJECTS the bare `true`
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
