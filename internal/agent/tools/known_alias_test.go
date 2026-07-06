package tools

import "testing"

// TestKnownRegisteredAlias_RedirectsHallucinatedEmailNames pins that a model-facing
// integration name (proton_bridge) or guessed verb maps to the real registered
// read_inbox tool, so "check my email" no longer dead-ends on a hallucinated tool
// call. Only maps to a target that is actually registered, and never re-aliases a
// real tool.
func TestKnownRegisteredAlias_RedirectsHallucinatedEmailNames(t *testing.T) {
	registered := map[string]bool{"read_inbox": true, "web_search": true}
	isReg := func(n string) bool { return registered[n] }

	for _, name := range []string{"proton_bridge", "proton-bridge", "check_email", "read_emails", "get_email", "check_inbox"} {
		got, changed := KnownRegisteredAlias(name, isReg)
		if !changed || got != "read_inbox" {
			t.Errorf("KnownRegisteredAlias(%q) = %q, changed=%v; want read_inbox, true", name, got, changed)
		}
	}

	// A real tool is never re-aliased.
	if got, changed := KnownRegisteredAlias("read_inbox", isReg); changed || got != "read_inbox" {
		t.Errorf("real tool must not be re-aliased: got %q changed=%v", got, changed)
	}
	// No alias when the target is not registered (e.g. email not configured).
	if _, changed := KnownRegisteredAlias("proton_bridge", func(string) bool { return false }); changed {
		t.Error("must not alias to an unregistered tool")
	}
	// Unknown names pass through unchanged.
	if got, changed := KnownRegisteredAlias("totally_made_up_tool", isReg); changed || got != "totally_made_up_tool" {
		t.Errorf("unknown name must pass through: got %q changed=%v", got, changed)
	}
}
