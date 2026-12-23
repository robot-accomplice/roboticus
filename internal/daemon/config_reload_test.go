package daemon

import (
	"context"
	"testing"

	"github.com/rs/zerolog"

	"kopos/internal/api"
	"kopos/internal/core"
)

func TestNewDaemonConfigWatcher_NilWithoutConfigPath(t *testing.T) {
	// Embedded/test boots construct the daemon without a config file; the
	// watcher must be skipped rather than polling an empty path.
	if w := newDaemonConfigWatcher("", api.NewEventBus(4), nil, nil, nil); w != nil {
		t.Fatal("expected nil watcher for empty config path")
	}
	if w := newDaemonConfigWatcher("   ", nil, nil, nil, nil); w != nil {
		t.Fatal("expected nil watcher for blank config path")
	}
}

func TestNewDaemonConfigWatcher_BuildsWatcher(t *testing.T) {
	w := newDaemonConfigWatcher("/tmp/kopos-test.toml", api.NewEventBus(4), nil, nil, nil)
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
