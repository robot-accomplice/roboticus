package daemon

import (
	"context"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/security"
	"roboticus/internal/testutil"
)

func TestToolRegistration_OmitsBashWhenConfinementUnsupportedAndEnabled(t *testing.T) {
	orig := security.CommandConfinementSupported
	t.Cleanup(func() { security.CommandConfinementSupported = orig })

	cfg := core.DefaultConfig()
	cfg.Sandbox.ConfineBash = true
	store := testutil.TempStore(t)

	// Unsupported host (e.g. Windows) with confine_bash=true: bash is omitted from both registries.
	security.CommandConfinementSupported = func() bool { return false }

	daemonReg := agent.NewToolRegistry()
	registerBuiltinTools(daemonReg, &cfg, store, nil, nil)
	if daemonReg.Get("bash") != nil {
		t.Fatal("daemon registry must not register bash when command confinement is unsupported and confine_bash=true")
	}

	benchReg, err := benchmarkToolRegistry(context.Background(), &cfg, store, nil)
	if err != nil {
		t.Fatalf("benchmarkToolRegistry: %v", err)
	}
	if benchReg.Get("bash") != nil {
		t.Fatal("benchmark registry must not register bash when command confinement is unsupported and confine_bash=true")
	}

	// Negative control: supported host (macOS/Linux) with confine_bash=true offers bash as before.
	security.CommandConfinementSupported = func() bool { return true }

	daemonRegSupported := agent.NewToolRegistry()
	registerBuiltinTools(daemonRegSupported, &cfg, store, nil, nil)
	if daemonRegSupported.Get("bash") == nil {
		t.Fatal("negative control failed: daemon registry must register bash when command confinement is supported")
	}
}
