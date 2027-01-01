package daemon

import (
	"testing"

	"roboticus/internal/core"
)

// sandbox.confine_bash is inverted on its way to the loop (BashUnconfined), so the one place a
// dropped negation would unconfine every bash command on every default install is pinned here.
func TestBashUnconfinedFromConfig(t *testing.T) {
	if bashUnconfined(core.DefaultConfig().Sandbox) {
		t.Fatal("a default config must confine bash")
	}
	if !bashUnconfined(core.SandboxCfg{ConfineBash: false}) {
		t.Fatal("confine_bash = false must reach the loop as an opt-out")
	}
}
