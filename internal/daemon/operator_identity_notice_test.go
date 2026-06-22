package daemon

import "testing"

// TestShouldNoticeOperatorIdentity encodes WHY the nudge fires: an existing
// instance has channel history (a real operator) but has not yet claimed it, so
// the operator is silently treated as a peer. It must NOT fire for already-claimed
// instances (operator IDs configured) or fresh installs (no channel history).
func TestShouldNoticeOperatorIdentity(t *testing.T) {
	cases := []struct {
		name                  string
		operatorIDsConfigured int
		candidateCount        int
		want                  bool
	}{
		{"unclaimed with history -> nudge", 0, 2, true},
		{"unclaimed single candidate -> nudge", 0, 1, true},
		{"already claimed -> silent", 1, 3, false},
		{"fresh install, no history -> silent", 0, 0, false},
		{"claimed and no history -> silent", 2, 0, false},
	}
	for _, c := range cases {
		if got := shouldNoticeOperatorIdentity(c.operatorIDsConfigured, c.candidateCount); got != c.want {
			t.Errorf("%s: shouldNoticeOperatorIdentity(%d,%d)=%v; want %v",
				c.name, c.operatorIDsConfigured, c.candidateCount, got, c.want)
		}
	}
}
