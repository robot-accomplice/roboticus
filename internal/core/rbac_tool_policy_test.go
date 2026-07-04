package core

import "testing"

func TestRoleToolPolicy_DeniesTool(t *testing.T) {
	var nilPol *RoleToolPolicy
	if nilPol.DeniesTool("bash") {
		t.Fatal("a nil policy must deny nothing")
	}
	if (&RoleToolPolicy{Mode: RoleToolPolicyDeny}).DeniesTool("bash") {
		t.Fatal("an empty tool list must deny nothing")
	}

	// deny-list: the listed tools are forbidden, everything else allowed.
	deny := &RoleToolPolicy{Mode: RoleToolPolicyDeny, Tools: []string{"bash", "write_file"}}
	if !deny.DeniesTool("bash") {
		t.Fatal("deny-list must forbid a listed tool")
	}
	if deny.DeniesTool("recall_memory") {
		t.Fatal("deny-list must allow an unlisted tool")
	}

	// allow-list: ONLY the listed tools are permitted.
	allow := &RoleToolPolicy{Mode: RoleToolPolicyAllow, Tools: []string{"recall_memory"}}
	if allow.DeniesTool("recall_memory") {
		t.Fatal("allow-list must permit a listed tool")
	}
	if !allow.DeniesTool("bash") {
		t.Fatal("allow-list must forbid an unlisted tool")
	}
}
