package pipeline

import (
	"testing"

	"roboticus/internal/core"
)

// applyThreatCautionCeiling must downgrade a privileged sender on injection-suspicious
// input REGARDLESS of how authority was resolved. The security bug it closes: the old
// stageAuthority only did Operator->Peer, so an RBAC-bound Peer kept Peer authority +
// RiskCaution tools under caution while the config path was capped to External — the
// RBAC path was MORE permissive on suspicious input (privilege escalation).
func TestApplyThreatCautionCeiling(t *testing.T) {
	ext, peer, op := core.AuthorityExternal, core.AuthorityPeer, core.AuthorityOperator
	cases := []struct {
		name               string
		authority, ceiling core.AuthorityLevel
		want               core.AuthorityLevel
		wantChanged        bool
	}{
		// THE FIX: a Peer (e.g. RBAC-bound) under the default External ceiling must cap to
		// External — previously left untouched, the gap the Auditor flagged.
		{"peer capped to external", peer, ext, ext, true},
		{"operator capped to external", op, ext, ext, true},
		{"external unchanged", ext, ext, ext, false},
		{"operator capped to peer ceiling", op, peer, peer, true},
		{"peer unchanged at peer ceiling", peer, peer, peer, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, changed := applyThreatCautionCeiling(tc.authority, tc.ceiling)
			if got != tc.want || changed != tc.wantChanged {
				t.Fatalf("applyThreatCautionCeiling(%v,%v) = (%v,%v), want (%v,%v)",
					tc.authority, tc.ceiling, got, changed, tc.want, tc.wantChanged)
			}
		})
	}
}
