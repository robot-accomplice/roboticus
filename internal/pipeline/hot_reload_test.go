package pipeline

import (
	"testing"

	"roboticus/internal/core"
)

func TestPipeline_ApplyHotConfig_UpdatesAndRollsBackLiveSettings(t *testing.T) {
	oldCfg := core.DefaultConfig()
	oldCfg.Agent.DelegationEnabled = true
	oldCfg.Security.AllowedPaths = []string{"/srv/alpha"}
	oldCfg.Obsidian.VaultPath = "/vault/old"
	oldCfg.Context.CheckpointEnabled = false
	oldCfg.Context.CheckpointIntervalTurns = 10
	oldCfg.Sessions.HistoryRehydrationMessages = 20

	p := New(PipelineDeps{
		Workspace:                  "/ws",
		AllowedPaths:               oldCfg.Security.AllowedPaths,
		ObsidianVault:              oldCfg.Obsidian.VaultPath,
		DelegationDisabled:         !oldCfg.Agent.DelegationEnabled,
		HistoryRehydrationMessages: oldCfg.Sessions.HistoryRehydrationMessages,
	})

	nextCfg := oldCfg
	nextCfg.Agent.DelegationEnabled = false
	nextCfg.Security.AllowedPaths = []string{"/srv/alpha", "/srv/beta"}
	nextCfg.Obsidian.VaultPath = "/vault/new"
	nextCfg.Context.CheckpointEnabled = true
	nextCfg.Context.CheckpointIntervalTurns = 4
	nextCfg.Sessions.HistoryRehydrationMessages = 40

	p.ApplyHotConfig(&nextCfg)

	roots := p.currentRoots()
	if len(roots.AllowedPaths) != 2 || roots.AllowedPaths[1] != "/srv/beta" {
		t.Fatalf("AllowedPaths = %v, want [/srv/alpha /srv/beta]", roots.AllowedPaths)
	}
	if roots.ObsidianVault != "/vault/new" {
		t.Fatalf("ObsidianVault = %q, want /vault/new", roots.ObsidianVault)
	}
	settings := p.currentSettings()
	if !settings.DelegationDisabled {
		t.Fatal("expected DelegationDisabled=true after hot reload")
	}
	if !settings.Checkpoint.Enabled || settings.Checkpoint.IntervalTurns != 4 {
		t.Fatalf("Checkpoint = %+v, want Enabled=true IntervalTurns=4", settings.Checkpoint)
	}
	if settings.HistoryRehydrationMessages != 40 {
		t.Fatalf("HistoryRehydrationMessages = %d, want 40", settings.HistoryRehydrationMessages)
	}

	// Rollback restores previous values.
	p.ApplyHotConfig(&oldCfg)
	if p.currentSettings().DelegationDisabled {
		t.Fatal("expected DelegationDisabled=false after rollback")
	}
	if p.currentRoots().ObsidianVault != "/vault/old" {
		t.Fatalf("ObsidianVault after rollback = %q, want /vault/old", p.currentRoots().ObsidianVault)
	}
}
