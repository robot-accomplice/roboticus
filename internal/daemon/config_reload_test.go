package daemon

import (
	"context"
	"testing"

	"github.com/rs/zerolog"

	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/pipeline"
)

func TestNewDaemonConfigWatcher_NilWithoutConfigPath(t *testing.T) {
	// Embedded/test boots construct the daemon without a config file; the
	// watcher must be skipped rather than polling an empty path.
	if w := newDaemonConfigWatcher("", api.NewEventBus(4), configReloadTargets{}); w != nil {
		t.Fatal("expected nil watcher for empty config path")
	}
	if w := newDaemonConfigWatcher("   ", nil, configReloadTargets{}); w != nil {
		t.Fatal("expected nil watcher for blank config path")
	}
}

func TestNewDaemonConfigWatcher_BuildsWatcher(t *testing.T) {
	w := newDaemonConfigWatcher("/tmp/roboticus-test.toml", api.NewEventBus(4), configReloadTargets{})
	if w == nil {
		t.Fatal("expected a watcher when config path is set")
	}
}

func TestLogLevelReloader_AppliesAndRestoresLevel(t *testing.T) {
	prev := zerolog.GlobalLevel()
	t.Cleanup(func() { zerolog.SetGlobalLevel(prev) })
	zerolog.SetGlobalLevel(zerolog.InfoLevel)

	oldCfg := core.DefaultConfig()
	oldCfg.Agent.LogLevel = "info"
	newCfg := core.DefaultConfig()
	newCfg.Agent.LogLevel = "debug"

	r := logLevelReloader{}

	// Changed level is applied.
	if err := r.ApplyConfig(context.Background(), &oldCfg, &newCfg); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if got := zerolog.GlobalLevel(); got != zerolog.DebugLevel {
		t.Fatalf("expected debug level after reload, got %s", got)
	}

	// Rollback contract: the watcher re-calls ApplyConfig with swapped
	// arguments; the previous level must come back.
	if err := r.ApplyConfig(context.Background(), &newCfg, &oldCfg); err != nil {
		t.Fatalf("rollback ApplyConfig: %v", err)
	}
	if got := zerolog.GlobalLevel(); got != zerolog.InfoLevel {
		t.Fatalf("expected info level after rollback, got %s", got)
	}
}

func TestLogLevelReloader_NoChangeIsNoOp(t *testing.T) {
	prev := zerolog.GlobalLevel()
	t.Cleanup(func() { zerolog.SetGlobalLevel(prev) })
	zerolog.SetGlobalLevel(zerolog.WarnLevel)

	cfg := core.DefaultConfig()
	cfg.Agent.LogLevel = "debug" // differs from current global, but old == new

	r := logLevelReloader{}
	if err := r.ApplyConfig(context.Background(), &cfg, &cfg); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if got := zerolog.GlobalLevel(); got != zerolog.WarnLevel {
		t.Fatalf("unchanged log_level must not touch the global level, got %s", got)
	}
}

func TestDaemonReloaders_HolderPipelineAndToolSearch(t *testing.T) {
	oldCfg := core.DefaultConfig()
	oldCfg.ToolSearch.TopK = 8
	oldCfg.ToolSearch.TokenBudget = 2000
	oldCfg.Agent.DelegationEnabled = true

	nextCfg := oldCfg
	nextCfg.ToolSearch.TopK = 14
	nextCfg.ToolSearch.TokenBudget = 4096
	nextCfg.ToolSearch.AlwaysInclude = []string{"read_file", "write_file"}
	nextCfg.Agent.DelegationEnabled = false

	holder := core.NewConfigHolder(&oldCfg)
	pipe := pipeline.New(pipeline.PipelineDeps{Workspace: "/ws"})
	pruner := &prunerAdapter{toolSearchCfg: resolveToolSearchConfig(oldCfg.ToolSearch)}
	access := &capabilitySummaryAdapter{access: pipeline.ConfiguredAccessFromConfig(&oldCfg)}

	hr := configHolderReloader{holder: holder}
	if err := hr.ApplyConfig(context.Background(), &oldCfg, &nextCfg); err != nil {
		t.Fatalf("configHolderReloader: %v", err)
	}
	if got := holder.Current().ToolSearch.TopK; got != 14 {
		t.Fatalf("holder TopK = %d, want 14", got)
	}
	if len(hr.OwnedConfigFields()) != 0 {
		t.Fatalf("configHolderReloader must not claim restart-only fields, got %v", hr.OwnedConfigFields())
	}

	pr := pipelineReloader{pipe: pipe, access: access}
	if err := pr.ApplyConfig(context.Background(), &oldCfg, &nextCfg); err != nil {
		t.Fatalf("pipelineReloader: %v", err)
	}

	tr := toolSearchReloader{pruner: pruner}
	if err := tr.ApplyConfig(context.Background(), &oldCfg, &nextCfg); err != nil {
		t.Fatalf("toolSearchReloader: %v", err)
	}
	gotSearch := pruner.resolvedSearchConfig(nil)
	if gotSearch.TopK != 14 || gotSearch.TokenBudget != 4096 {
		t.Fatalf("pruner toolSearchCfg = %+v, want TopK=14 TokenBudget=4096", gotSearch)
	}

	// Rollback restores previous toolSearchCfg and holder.
	if err := tr.ApplyConfig(context.Background(), &nextCfg, &oldCfg); err != nil {
		t.Fatalf("toolSearchReloader rollback: %v", err)
	}
	if got := pruner.resolvedSearchConfig(nil).TopK; got != 8 {
		t.Fatalf("pruner TopK after rollback = %d, want 8", got)
	}
}
