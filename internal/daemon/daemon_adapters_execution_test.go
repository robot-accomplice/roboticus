package daemon

import (
	"testing"

	"roboticus/internal/core"
)

// The operator's turn-ceiling lever must actually reach the loop. A non-positive configured value
// means AUTO -- returning it verbatim would cap a run at zero turns, i.e. no work at all.
func TestEffectiveMaxTurns(t *testing.T) {
	const auto = core.DefaultMaxReactTurns
	cases := []struct {
		name             string
		configured, want int
	}{
		{"unset means auto", 0, auto},
		{"negative can never be a ceiling", -1, auto},
		{"operator raises the ceiling", 200, 200},
		{"operator lowers the ceiling", 5, 5},
	}
	for _, tc := range cases {
		if got := effectiveMaxTurns(tc.configured, auto); got != tc.want {
			t.Errorf("%s: effectiveMaxTurns(%d) = %d, want %d", tc.name, tc.configured, got, tc.want)
		}
	}
}
