package core

// Code organization: test file split by responsibility (~500-line cap).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A rejected change must leave the FILE agreeing with the running process.
//
// THE DEFECT THIS PINS. The lifecycle took a file snapshot on entry and restored it if a reloader
// rejected the change. That was unfixable in place, because a change reaches the lifecycle only
// AFTER it has landed on disk: the config service writes the patch and then notifies, and the
// watcher only notices a file that has already changed. The snapshot therefore captured the
// rejected config, and restoring it wrote that config over itself. The revert read as present in
// the code, emitted no error, and did nothing.
//
// The consequence was worst on the watcher path, which has no caller to compensate: a rejected
// config stayed on disk, the watcher had already recorded its hash as seen, and in-memory rollback
// kept the process on the previous config. Disk said one thing, the daemon ran another, and
// nothing reconciled them until someone edited the file again.
//
// The fix writes the lifecycle's own last-good config back, which cannot be stale. This test
// drives the DISK-TRIGGERED path specifically (write the file first, then notify), because that is
// the ordering the snapshot approach could not survive and a test that applies from memory would
// pass against the broken version.
func TestConfigLifecycle_RejectedChangeRestoresTheRunningConfigOnDisk(t *testing.T) {
	dir := t.TempDir()
	setHome(t, dir)
	path := filepath.Join(dir, "roboticus.toml")

	good := DefaultConfig()
	good.NormalizePaths()
	good.Agent.LogLevel = "info"
	goodBytes, err := MarshalTOML(&good)
	if err != nil {
		t.Fatalf("marshal good config: %v", err)
	}
	if err := os.WriteFile(path, goodBytes, ConfigFilePerm); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	lc := NewConfigLifecycle(&good, nil)
	lc.SetConfigPath(path)
	lc.Register("rejecter", &mockLifecycleReloader{
		fn: func(context.Context, *Config, *Config) error {
			return errors.New("this reloader refuses every change")
		},
	})

	// The disk-triggered ordering: the new config is ALREADY on the file when the lifecycle
	// hears about it, exactly as the config service and the watcher both arrive.
	rejected := good
	rejected.Agent.LogLevel = "debug"
	rejectedBytes, err := MarshalTOML(&rejected)
	if err != nil {
		t.Fatalf("marshal rejected config: %v", err)
	}
	if err := os.WriteFile(path, rejectedBytes, ConfigFilePerm); err != nil {
		t.Fatalf("write rejected config: %v", err)
	}

	if err := lc.NotifyFileChanged(context.Background(), path, SourceHTTPPatch); err == nil {
		t.Fatal("the reloader rejected the change, so the lifecycle must report failure")
	}

	onDisk, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("the reverted file must still parse: %v", err)
	}
	if onDisk.Agent.LogLevel != "info" {
		t.Fatalf("on-disk log level is %q after a rejected change, want %q: the file still holds "+
			"the config the reloaders refused, so disk and the running daemon disagree and nothing "+
			"reconciles them until the file is edited again", onDisk.Agent.LogLevel, "info")
	}
	if lc.Current().Agent.LogLevel != "info" {
		t.Fatalf("in-memory config is %q; the rejected change must not have been committed",
			lc.Current().Agent.LogLevel)
	}
}

// First apply has no last-good config, so there is nothing to restore. Writing defaults over an
// operator's file would be worse than leaving it alone.
func TestConfigLifecycle_FirstApplyRejectionLeavesTheFileAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")

	cfg := DefaultConfig()
	cfg.NormalizePaths()
	cfg.Agent.LogLevel = "debug"
	raw, err := MarshalTOML(&cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, raw, ConfigFilePerm); err != nil {
		t.Fatalf("seed: %v", err)
	}

	lc := NewConfigLifecycle(nil, nil) // no last-good config
	lc.SetConfigPath(path)
	lc.Register("rejecter", &mockLifecycleReloader{
		fn: func(context.Context, *Config, *Config) error { return errors.New("refused") },
	})

	if err := lc.NotifyFileChanged(context.Background(), path, SourceFilePoll); err == nil {
		t.Fatal("expected the rejection to surface")
	}

	after, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("file must be untouched and still parse: %v", err)
	}
	if after.Agent.LogLevel != "debug" {
		t.Fatalf("on-disk log level is %q; with no last-good config the operator's file must be "+
			"left exactly as it was, not overwritten with defaults", after.Agent.LogLevel)
	}
}

// A rejected change must never copy an env-only secret into the config file.
//
// THE DEFECT THIS PINS. The revert serialized the IN-MEMORY last-good config. That config is
// the effective one: it carries process overrides (ROBOTICUS_API_KEY and flags), which exist only in
// the environment. Marshalling it wrote the env-only API key to disk in clear text, in a file
// the operator never asked to hold that key. Restoring the previous FILE bytes cannot leak,
// because those bytes never held the secret.
func TestConfigLifecycle_RejectedChangeNeverWritesAnEnvOnlySecretToTheFile(t *testing.T) {
	t.Cleanup(func() { SetProcessConfigOverrides(nil) })
	const envSecret = "env-only-secret-must-not-reach-disk"
	SetProcessConfigOverrides(map[string]string{"server.api_key": envSecret})

	path := filepath.Join(t.TempDir(), "roboticus.toml")
	writeOverrideTestConfig(t, path, "[agent]\nlog_level = \"info\"\n")

	lc := NewConfigLifecycle(nil, nil)
	lc.SetConfigPath(path)
	// First apply succeeds and becomes the last-good config, with the env key merged in.
	if err := lc.ApplyFromFile(context.Background(), path); err != nil {
		t.Fatalf("seed apply: %v", err)
	}
	if lc.Current().Server.APIKey != envSecret {
		t.Fatalf("precondition: the running config must carry the env key, got %q", lc.Current().Server.APIKey)
	}
	lc.Register("rejecter", &mockLifecycleReloader{
		fn: func(context.Context, *Config, *Config) error { return errors.New("refused") },
	})

	writeOverrideTestConfig(t, path, "[agent]\nlog_level = \"debug\"\n")
	if err := lc.NotifyFileChanged(context.Background(), path, SourceHTTPPatch); err == nil {
		t.Fatal("the reloader rejected the change, so the lifecycle must report failure")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config file: %v", err)
	}
	if strings.Contains(string(raw), envSecret) {
		t.Fatalf("the env-only API key was written into the config file:\n%s", raw)
	}
	onDisk, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("the reverted file must still parse: %v", err)
	}
	if onDisk.Agent.LogLevel != "info" {
		t.Fatalf("on-disk log level is %q, want the last-good %q", onDisk.Agent.LogLevel, "info")
	}
}
