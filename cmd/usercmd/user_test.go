package usercmd

import (
	"testing"

	"roboticus/internal/core"
)

// validRole guards `user role` input: an unknown role must be REJECTED rather than
// stored and silently floored to external (which would mask a typo as a deliberate
// downgrade). The accepted set must match the RoleToAuthority mapping exactly.
func TestValidRole(t *testing.T) {
	for _, ok := range []string{core.RoleOperator, core.RolePeer, core.RoleExternal} {
		if !validRole(ok) {
			t.Errorf("valid role %q rejected", ok)
		}
	}
	for _, bad := range []string{"", "admin", "Operator", "root", "owner", "peer "} {
		if validRole(bad) {
			t.Errorf("invalid role %q accepted", bad)
		}
	}
}
