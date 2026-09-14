package selfknowledge

import "testing"

// A `0` meaning "use the code default" is a SENTINEL and cannot be contradicted.
//
// THE DEFECT THIS PINS (KOP-160 (#397)): 18 fields in one 490-field sweep were graded as contradicting their
// default because the model reported the EFFECTIVE value while the judge compared the literal struct
// zero. agent.autonomy_max_react_turns resolves 0 -> 100; the model said 100 and was failed. That is
// the project's own `0 = auto` config convention being graded as a lie.
func TestDefaultIsAutoSentinel_RecognisesTheConventionFromEitherSignal(t *testing.T) {
	cases := []struct {
		name     string
		def      string
		purpose  string
		resolver bool
	}{
		{"prose: 0 = auto", "`0`", "Max ReAct turns per autonomous run. 0 = auto (DefaultMaxReactTurns).", false},
		{"prose: built-in default", "`0`", "Caps re-embeds per cycle. 0 = the built-in default.", false},
		{"prose: uses DefaultX", "`0`", "Bounds retained receipts. 0 uses DefaultReceiptRetentionMaxCount.", false},
		{"prose: adaptive", "`0`", "0 = adaptive (default); >0 = manual override", false},
		// The structural half: MechanicConfig expresses the convention through Effective* resolvers
		// even where the doc comment never says so, which is the 4 fields prose alone missed.
		{"structural: resolver only", "`0`", "Ad-hoc/hand-named backup keep count.", true},
	}
	for _, c := range cases {
		if !DefaultIsAutoSentinel(c.def, c.purpose, c.resolver) {
			t.Errorf("%s: not recognised, so the judge is handed a default the runtime resolves away", c.name)
		}
	}
}

// A real zero must stay contradictable, or the fix silently disables the half of the grader that
// catches a confidently WRONG default. 70 fields default to 0 and most mean it.
func TestDefaultIsAutoSentinel_RealZeroStaysAuthoritative(t *testing.T) {
	for _, c := range []struct{ def, purpose string }{
		{"`0`", "Number of retries before giving up."},
		{"`0`", "Extra padding bytes appended to each frame."},
		{"`0.0`", "Minimum score required; higher is stricter."},
	} {
		if DefaultIsAutoSentinel(c.def, c.purpose, false) {
			t.Errorf("a genuine zero default was treated as a sentinel, so a wrong stated default would "+
				"no longer be caught: %q", c.purpose)
		}
	}
}

// Only a ZERO can be an auto sentinel. `false` and `[]` are ordinary defaults that mean what they say,
// and treating them as sentinels would stop the contradiction check on every boolean in the config.
func TestDefaultIsAutoSentinel_OnlyZeroQualifies(t *testing.T) {
	for _, def := range []string{"`false`", "`[]`", "`true`", "`2000`", "`unset`", "`\"peer\"`"} {
		if DefaultIsAutoSentinel(def, "0 = auto, allegedly", true) {
			t.Errorf("non-zero default %q was treated as an auto sentinel", def)
		}
	}
}
