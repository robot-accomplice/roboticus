package pipeline

import "testing"

// TestPreferLocalModelForTurn pins the no-bleed invariant: the agency-scoped
// per-turn prefer-local flag must route ONLY autonomous turns to a local model,
// never an interactive user turn (which would silently downgrade a human
// conversation to a weaker local model). The global flag still applies to all.
func TestPreferLocalModelForTurn(t *testing.T) {
	cases := []struct {
		name                                string
		global, autonomous, turnPreferLocal bool
		want                                bool
	}{
		{"interactive turn must NOT inherit agency flag", false, false, true, false},
		{"autonomous turn honors agency flag", false, true, true, true},
		{"autonomous turn without flag stays cloud", false, true, false, false},
		{"global prefer-local applies to interactive", true, false, false, true},
		{"neither set", false, false, false, false},
	}
	for _, c := range cases {
		if got := preferLocalModelForTurn(c.global, c.autonomous, c.turnPreferLocal); got != c.want {
			t.Errorf("%s: preferLocalModelForTurn(%v,%v,%v)=%v want %v",
				c.name, c.global, c.autonomous, c.turnPreferLocal, got, c.want)
		}
	}
}
