package api

import (
	"context"
	"encoding/json"
	"roboticus/internal/testutil"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// TestWebSocketControl_AppInstall covers the dashboard app.catalog.install control:
// it requires a name, installs by name from the configured apps.source, and reports
// the materialized profile. HOME is overridden so core.ConfigDir() resolves to a temp
// dir — the install never touches the real ~/.roboticus.
func TestWebSocketControl_AppInstall(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	testutil.SetHome(t, home) // Windows resolves the home dir via USERPROFILE

	coll := t.TempDir()
	appDir := filepath.Join(coll, "test-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "[package]\nname = \"test-app\"\nversion = \"1.0.0\"\n[profile]\nagent_name = \"T\"\nagent_id = \"t\"\n"
	if err := os.WriteFile(filepath.Join(appDir, "manifest.toml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := core.DefaultConfig()
	cfg.Apps.Source = coll

	noName, _ := json.Marshal(ControlCommand{Command: controlAppInstall, Patch: map[string]any{"request_id": "r0"}})
	if m := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg}, noName); m.Type != "app.install.error" {
		t.Fatalf("missing name: type = %q, want app.install.error", m.Type)
	}

	payload, _ := json.Marshal(ControlCommand{Command: controlAppInstall, Patch: map[string]any{"request_id": "r1", "name": "test-app"}})
	msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Config: &cfg}, payload)
	if msg.Type != "app.install.updated" {
		t.Fatalf("type = %q, data = %#v", msg.Type, msg.Data)
	}
	data, _ := msg.Data.(map[string]any)
	if data["status"] != "installed" || data["profile"] != "test-app" {
		t.Fatalf("unexpected data: %#v", msg.Data)
	}
	if _, err := os.Stat(filepath.Join(home, ".roboticus", "profiles", "test-app", "roboticus.toml")); err != nil {
		t.Errorf("profile not materialized under isolated home: %v", err)
	}
}
