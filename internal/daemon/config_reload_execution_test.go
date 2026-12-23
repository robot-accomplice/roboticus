package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"kopos/internal/agent/policy"
	"kopos/internal/core"
)

func TestExecutionReloader_LiveApplyAndRollback(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	extra := filepath.Join(t.TempDir(), "extra")

	oldCfg := core.DefaultConfig()
	oldCfg.Agent.Workspace = ws
	oldCfg.Agent.AutonomyMaxReactTurns = 12
	oldCfg.Agent.AutonomyMaxTurnDurationSecs = 90
	oldCfg.Security.UntrustedTaint = true

	nextCfg := oldCfg
	nextCfg.Agent.AutonomyMaxReactTurns = 24
	nextCfg.Agent.AutonomyMaxTurnDurationSecs = 180
	nextCfg.Security.AllowedPaths = []string{extra}
	nextCfg.Sandbox.AllowedPaths = []string{extra}
	nextCfg.Security.UntrustedTaint = false

	exec := &executorAdapter{}
	exec.ApplyHotConfig(&oldCfg)
	pol := policy.NewEngine(policy.Config{
		WorkspaceOnly: true,
		Workspace:     ws,
	})

	reloader := executionReloader{exec: exec, policy: pol}
	if err := reloader.ApplyConfig(context.Background(), &oldCfg, &nextCfg); err != nil {
		t.Fatalf("ApplyConfig(old->next): %v", err)
	}
	if exec.maxReactTurns != 24 {
		t.Errorf("maxReactTurns = %d, want 24", exec.maxReactTurns)
	}
	if exec.maxTurnDuration != 180*time.Second {
		t.Errorf("maxTurnDuration = %v, want 180s", exec.maxTurnDuration)
	}
	if !exec.untrustedTaintOff {
		t.Errorf("untrustedTaintOff = false, want true")
	}
	if len(exec.bashExtraWritableRoots) != 1 || exec.bashExtraWritableRoots[0] != extra {
		t.Errorf("bashExtraWritableRoots = %v, want [%s]", exec.bashExtraWritableRoots, extra)
	}

	// Rollback: ConfigWatcher calls ApplyConfig with swapped arguments (next, old).
	if err := reloader.ApplyConfig(context.Background(), &nextCfg, &oldCfg); err != nil {
		t.Fatalf("ApplyConfig(rollback): %v", err)
	}
	if exec.maxReactTurns != 12 || exec.maxTurnDuration != 90*time.Second || exec.untrustedTaintOff {
		t.Errorf("rollback failed: maxReactTurns=%d dur=%v untrustedTaintOff=%v",
			exec.maxReactTurns, exec.maxTurnDuration, exec.untrustedTaintOff)
	}
}
