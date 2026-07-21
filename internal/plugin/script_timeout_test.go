package plugin

import (
	"testing"
	"time"
)

// TestWithPolicy_OperatorCeilingClampsAPluginDeclaredTimeout pins the fix for an inert knob that
// was also a real hole.
//
// The script timeout came from the PLUGIN'S OWN manifest, so a plugin could declare
// timeout_seconds = 86400 and hold a script process for a day. Meanwhile
// skills.script_timeout_seconds had ZERO readers anywhere in the codebase: an operator setting a
// 10-second limit got nothing at all. The operator's value is a CEILING, not a default -- the
// party running the machine outranks the party shipping the plugin.
func TestWithPolicy_OperatorCeilingClampsAPluginDeclaredTimeout(t *testing.T) {
	greedy := NewScriptPlugin(Manifest{Name: "greedy", Version: "1", TimeoutSeconds: 86400}, t.TempDir())
	greedy.WithPolicy(PermissionPolicy{MaxTimeoutSeconds: 30})

	if greedy.timeout != 30*time.Second {
		t.Fatalf("a plugin must not out-declare the operator's ceiling: got %v, want 30s", greedy.timeout)
	}
}

// TestWithPolicy_PluginMayStillAskForLess: the ceiling bounds the maximum, it does not force
// every plugin up to it. A plugin that knows it should die after 5s keeps that.
func TestWithPolicy_PluginMayStillAskForLess(t *testing.T) {
	modest := NewScriptPlugin(Manifest{Name: "modest", Version: "1", TimeoutSeconds: 5}, t.TempDir())
	modest.WithPolicy(PermissionPolicy{MaxTimeoutSeconds: 30})

	if modest.timeout != 5*time.Second {
		t.Fatalf("a ceiling must not raise a plugin's own shorter timeout: got %v, want 5s", modest.timeout)
	}
}

// TestWithPolicy_NoCeilingLeavesThePluginsOwnValue pins the 0=auto convention: an operator who
// sets nothing keeps today's behaviour rather than having a limit invented for them.
func TestWithPolicy_NoCeilingLeavesThePluginsOwnValue(t *testing.T) {
	p := NewScriptPlugin(Manifest{Name: "p", Version: "1", TimeoutSeconds: 120}, t.TempDir())
	p.WithPolicy(PermissionPolicy{})

	if p.timeout != 120*time.Second {
		t.Fatalf("with no operator ceiling the plugin's own timeout stands: got %v", p.timeout)
	}
}

// TestNewScriptPlugin_DefaultsWhenTheManifestIsSilent: a manifest with no timeout must not mean
// "run forever".
func TestNewScriptPlugin_DefaultsWhenTheManifestIsSilent(t *testing.T) {
	p := NewScriptPlugin(Manifest{Name: "p", Version: "1"}, t.TempDir())
	if p.timeout != DefaultScriptTimeout {
		t.Fatalf("a silent manifest must fall back to the default bound: got %v", p.timeout)
	}
}
