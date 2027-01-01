package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestNew_FullBootstrap(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/daemon_test.db"

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if d == nil {
		t.Fatal("nil")
	}
	if d.store == nil {
		t.Error("store should be initialized")
	}
	if d.llm == nil {
		t.Error("llm should be initialized")
	}
	if d.pipe == nil {
		t.Error("pipeline should be initialized")
	}
	if d.router == nil {
		t.Error("router should be initialized")
	}
	if d.appState == nil {
		t.Error("appState should be initialized")
	}
	if d.eventBus == nil {
		t.Error("eventBus should be initialized")
	}
	if d.bgWorker == nil {
		t.Error("bgWorker should be initialized")
	}

	// Clean shutdown.
	_ = d.Stop(nil)
}

func TestNew_CustomConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/custom.db"
	cfg.Server.Port = 9999
	cfg.Agent.Name = "TestBot"

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if d.cfg.Server.Port != 9999 {
		t.Errorf("port = %d", d.cfg.Server.Port)
	}
	if d.cfg.Agent.Name != "TestBot" {
		t.Errorf("name = %s", d.cfg.Agent.Name)
	}
	_ = d.Stop(nil)
}

func TestDaemon_StopIdempotent(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/idem.db"

	d, _ := New(&cfg, BootOptions{})

	// Stop is called from the signal handler AND from the service manager, so a double stop is the
	// normal shutdown path, not an edge case. The second call must succeed: an error there makes a
	// clean shutdown look like a failed one in the exit code the service manager reads.
	if err := d.Stop(nil); err != nil {
		t.Fatalf("first Stop: %v", err)
	}
	if err := d.Stop(nil); err != nil {
		t.Errorf("second Stop returned %v: a double shutdown is the normal path and must not report failure", err)
	}
}

func TestNew_LoadsPluginRegistryIntoAppState(t *testing.T) {
	dir := t.TempDir()
	pluginDir := filepath.Join(dir, "plugins", "echo")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `
name = "echo-plugin"
version = "1.0.0"
description = "daemon startup plugin"

[[tools]]
name = "echo"
description = "Echo tool"
dangerous = false
parameters_schema = '{"type":"object","properties":{"text":{"type":"string"}}}'
`
	if err := os.WriteFile(filepath.Join(pluginDir, "manifest.toml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(dir, "plugins.db")
	cfg.Plugins.Dir = filepath.Join(dir, "plugins")

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer func() { _ = d.Stop(nil) }()

	if d.appState == nil || d.appState.Plugins == nil {
		t.Fatal("plugin registry should be initialized on app state")
	}
	if got := len(d.appState.Plugins.List()); got != 1 {
		t.Fatalf("plugin count = %d, want 1", got)
	}
	tools := d.appState.Plugins.AllTools()
	if len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("plugin tools = %+v, want echo", tools)
	}
	if d.appState.Tools.Get("echo") == nil {
		t.Fatal("plugin tool should be registered in main tool registry")
	}
}

func TestInstall_InvalidConfig(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Database.Path = "/nonexistent/deep/path/db.sqlite"

	// Install either succeeds or fails depending on the host's service manager, so no single verdict
	// can be demanded. What CAN be demanded is that the outcome is honest: a failure must carry a
	// reason. `roboticus daemon install` printing a bare non-zero exit with no explanation is the
	// operator-facing defect, and "just exercise" could not see it.
	//
	// v1.0.6: Install takes a configPath so the installed service is pinned to the operator's
	// explicit config; a test-only placeholder is passed here.
	err := Install(&cfg, "/nonexistent/roboticus.toml")
	if err != nil && strings.TrimSpace(err.Error()) == "" {
		t.Error("Install failed with an EMPTY error: the operator gets a non-zero exit and no reason")
	}
	if err != nil {
		t.Logf("service manager rejected the install on this host (a legitimate outcome): %v", err)
	}
}

func TestStatus_NotInstalled(t *testing.T) {
	cfg := core.DefaultConfig()

	// With nothing installed and no PID file, Status must report a KNOWN state. An empty string with
	// a nil error is the failure worth catching: `roboticus daemon status` would print nothing and
	// the operator would read that as "fine".
	status, err := Status(&cfg)
	if err != nil {
		// A service manager that cannot be queried at all is a legitimate outcome on a CI box; the
		// requirement is that it says so rather than returning a blank success.
		t.Logf("service manager unavailable on this host: %v", err)
		return
	}
	if strings.TrimSpace(status) == "" {
		t.Error("Status returned an EMPTY state with no error: `daemon status` would print nothing and read as healthy")
	}
}
