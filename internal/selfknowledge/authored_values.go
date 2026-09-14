package selfknowledge

import (
	"regexp"
	"strings"
)

// entryCountRendering matches the generator's summary of a list default ("3 entries"), which is a
// count rather than a value.
var entryCountRendering = regexp.MustCompile(`^\d+ entr(y|ies)$`)

// The field manifest renders "this field has no such value" as a SENTINEL rather than as an empty
// string, and both sides of the manifest must agree on the spelling. cmd/gen-config-doc writes these;
// the grader reads them. They live here, in the package that owns Field, so there is ONE definition
// instead of a literal duplicated across a generator and a consumer that can drift apart.
const (
	// NoDefaultRendering is what a field with no authored default looks like in the manifest.
	NoDefaultRendering = "unset"
	// NoPermittedRendering is what a field with no authored permitted-value set looks like.
	NoPermittedRendering = "n/a"
)

// HasAuthoredValue reports whether a manifest cell carries a real authored value, as opposed to a
// sentinel meaning there is nothing to state.
//
// THE DEFECT THIS CLOSES: checkContradiction skips its second model call when a field has nothing to
// contradict, and tested that with `strings.TrimSpace(field.Default) == ""`. But the manifest never
// writes an empty string for a missing default -- it writes `unset` (133 of 490 fields) and `n/a`
// (471 of 490). So the skip never fired, and the judge was handed a non-existent default and asked
// whether the answer contradicted it.
//
// It duly found contradictions. providers.chat_path was graded WRONG for saying the default is an
// empty string, on the grounds that "the authoritative default is `unset`" -- which for a Go string
// is the same value, and is exactly how docs/configuration.md documents it. 129 fields have nothing
// authored in EITHER column, so a quarter of the sweep was exposed to that false negative, and at a
// 490/490 bar a single one blocks the gate.
//
// Backticks are stripped because the default cell carries markdown formatting (`unset`) while the
// permitted cell does not (n/a). Comparing raw would match one and miss the other.
// trimCell strips the markdown formatting and whitespace a manifest cell carries, so the default cell
// (`0`, backticked) and the permitted cell (n/a, not) compare on the same footing.
func trimCell(cell string) string {
	return strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(cell), "`")))
}

func HasAuthoredValue(cell string) bool {
	v := trimCell(cell)
	switch v {
	case "", NoDefaultRendering, NoPermittedRendering:
		return false
	}
	// "3 entries" is the generator COUNTING a list default, not stating it. A count cannot be
	// contradicted, and treating it as a value failed agency.allowed_action_classes for correctly
	// enumerating ["observe","summarize","diagnose"] against "the authoritative default is 3 entries".
	if entryCountRendering.MatchString(v) {
		return false
	}
	return true
}
