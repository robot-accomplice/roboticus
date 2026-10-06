package selfknowledge

import "testing"

// THE DEFECT THIS PINS: the manifest renders "no such value" as a SENTINEL, never as an empty string.
// checkContradiction's skip tested for emptiness, so it never fired, and the judge was asked whether
// an answer contradicted a default that does not exist.
//
// It said yes. providers.chat_path was graded WRONG for stating the default is an empty string,
// because "the authoritative default is `unset`" -- the same value for a Go string, and exactly how
// docs/configuration.md documents it. 129 of 490 fields have nothing authored in either column, and at
// a 490/490 bar one false negative blocks the gate.
func TestHasAuthoredValue_TreatsTheManifestSentinelsAsNothing(t *testing.T) {
	// The generator writes the default cell WITH backticks and the permitted cell WITHOUT, so both
	// spellings must be recognised. Comparing raw would match one and miss the other.
	for _, cell := range []string{"", "   ", "unset", "`unset`", "UNSET", "n/a", "`n/a`", "N/A"} {
		if HasAuthoredValue(cell) {
			t.Errorf("HasAuthoredValue(%q) = true; the sweep then asks the judge about a value that does not exist", cell)
		}
	}
}

// Real values must still count, or the fix silently disables the contradiction check entirely and a
// confidently wrong default starts scoring as correct. That is the failure this half of the grader
// exists to catch, so it must not be traded away.
func TestHasAuthoredValue_RealValuesStillCount(t *testing.T) {
	for _, cell := range []string{"`0`", "`false`", "`[]`", "`2000`", "`\"peer\"`", "0", "false",
		"External \\| Peer \\| SelfGenerated \\| Operator"} {
		if !HasAuthoredValue(cell) {
			t.Errorf("HasAuthoredValue(%q) = false; a real authored value would stop being checked for contradictions", cell)
		}
	}
}

// `[]` and `0` are the interesting ones and get their own test, because they are the values a reader
// most easily mistakes for "nothing". An empty list IS an authored default: a field defaulting to []
// can be contradicted by an answer claiming it defaults to a populated list, and 36 fields default
// to [] while 70 default to 0.
func TestHasAuthoredValue_EmptyListAndZeroAreAuthoredValues(t *testing.T) {
	for _, cell := range []string{"`[]`", "`0`", "`0.0`", "`\"\"`"} {
		if !HasAuthoredValue(cell) {
			t.Errorf("HasAuthoredValue(%q) = false, but that is a real default a wrong answer can contradict", cell)
		}
	}
}
