package core

import "testing"

func TestRolePresets(t *testing.T) {
	all := RolePresets()
	if len(all) == 0 {
		t.Fatal("expected built-in role presets")
	}
	for _, p := range all {
		got, ok := RolePresetByName(p.Name)
		if !ok || got.Name != p.Name {
			t.Fatalf("preset %q not resolvable by name", p.Name)
		}
		// The preset's authority must be code-defined and recognized by RoleToAuthority
		// (the non-escalation invariant: no config/DB can raise it).
		if RoleToAuthority(p.Name) != p.Authority {
			t.Errorf("RoleToAuthority(%q)=%v want %v", p.Name, RoleToAuthority(p.Name), p.Authority)
		}
		if !ValidRoleToolPolicyMode(p.PolicyMode) {
			t.Errorf("preset %q has invalid policy mode %q", p.Name, p.PolicyMode)
		}
		if tp := p.ToolPolicy(); tp.Role != p.Name {
			t.Errorf("preset %q ToolPolicy role=%q want %q", p.Name, tp.Role, p.Name)
		}
	}

	// read-only floors at external authority and is an allow-list.
	if ro, ok := RolePresetByName("read-only"); !ok || ro.Authority != AuthorityExternal || ro.PolicyMode != RoleToolPolicyAllow {
		t.Fatalf("read-only preset must be external + allow-list, got %+v ok=%v", ro, ok)
	}
	// assistant is a peer that denies bash but allows everyday tools.
	as, ok := RolePresetByName("assistant")
	if !ok || as.Authority != AuthorityPeer {
		t.Fatalf("assistant preset must be a peer, got %+v ok=%v", as, ok)
	}
	asPolicy := as.ToolPolicy()
	if !asPolicy.DeniesTool("bash") {
		t.Error("assistant preset must deny bash")
	}
	if asPolicy.DeniesTool("recall_memory") {
		t.Error("assistant preset must allow recall_memory")
	}
	// An unknown role still floors at external.
	if RoleToAuthority("nonexistent-role") != AuthorityExternal {
		t.Error("an unknown role must floor at external authority")
	}
}
