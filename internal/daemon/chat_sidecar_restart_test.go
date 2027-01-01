package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// A disabled host: RestartChatSidecar must STOP the running sidecar (cancel + wait on its
// done) and NOT relaunch — so toggling the host off takes effect live, no daemon restart.
func TestRestartChatSidecar_DisabledStopsAndDoesNotRelaunch(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(cfgPath, []byte("[models.local_chat_host]\nenable = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	core.SetConfigFilePathOverride(cfgPath)
	t.Cleanup(func() { core.SetConfigFilePathOverride("") })

	d := &Daemon{}
	d.runtimeCtx = context.Background()
	stopped := false
	d.chatSidecarStop = func() { stopped = true }
	done := make(chan struct{})
	close(done) // simulate the old sidecar having already exited
	d.chatSidecarDone = done

	if err := d.RestartChatSidecar(context.Background()); err != nil {
		t.Fatalf("disabled restart should succeed (stop, no relaunch): %v", err)
	}
	if !stopped {
		t.Error("RestartChatSidecar should have stopped the running sidecar")
	}
	if d.chatSidecarStop != nil || d.chatSidecarDone != nil {
		t.Error("stop/done should be cleared after a disabled restart (no relaunch)")
	}
}

// An enabled host with no provisioned llama-server binary must error BEFORE launching
// (rather than spawning a doomed process), so the caller can report it.
func TestRestartChatSidecar_EnabledWithoutBinaryErrors(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "roboticus.toml")
	// enable=true with no GGUF falls back to the bundled floor spec, so the host is
	// "enabled"; the binary lives under the (nonexistent) instance dir, so Stat fails.
	// Single-quoted TOML literal string: a Windows path (C:\Users\...) in a double-quoted
	// string would parse backslashes as escapes (\U -> "non-hex character").
	if err := os.WriteFile(cfgPath, []byte("[database]\npath = '"+filepath.Join(dir, "state.db")+"'\n\n[models.local_chat_host]\nenable = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	core.SetConfigFilePathOverride(cfgPath)
	t.Cleanup(func() { core.SetConfigFilePathOverride("") })

	d := &Daemon{}
	d.runtimeCtx = context.Background()

	err := d.RestartChatSidecar(context.Background())
	if err == nil {
		t.Fatal("enabled host without a provisioned llama-server binary should error, not launch")
	}
	if !strings.Contains(err.Error(), "not provisioned") {
		t.Fatalf("error should explain the binary is not provisioned, got: %v", err)
	}
}
