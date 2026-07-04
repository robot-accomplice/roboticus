package core

import "testing"

// TestRoleToAuthority pins the single code-defined role->authority mapping.
// It encodes WHY the default branch matters: an unknown or empty role must NOT
// be silently promoted — it floors at External, the lowest trust the pipeline
// gates on. If someone widens the mapping (e.g. defaults a blank role to Peer),
// this test fails loudly.
func TestRoleToAuthority(t *testing.T) {
	cases := []struct {
		role string
		want AuthorityLevel
	}{
		{RoleOperator, AuthorityOperator},
		{RolePeer, AuthorityPeer},
		{RoleExternal, AuthorityExternal},
		{"", AuthorityExternal},
		{"admin", AuthorityExternal},    // unknown role is not promoted
		{"Operator", AuthorityExternal}, // case-sensitive: only the exact const maps
	}
	for _, c := range cases {
		if got := RoleToAuthority(c.role); got != c.want {
			t.Errorf("RoleToAuthority(%q) = %v, want %v", c.role, got, c.want)
		}
	}
}
