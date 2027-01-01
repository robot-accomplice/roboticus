package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

// KOP-490: running a config-mutating command (such as `roboticus channels connect telegram`)
// against a separate instance via `-c <eval-dir>/roboticus.toml` must:
//  1. write ONLY the patched keys into the file (leaving unset defaults unmaterialized),
//  2. never write any home `~/.roboticus` path into the instance file, and
//  3. resolve all unset instance-owned paths (providers_file, server.log_dir, wallet.path,
//     plugins.dir, agent.workspace, database.path, and ResolveDaemonLogFilePath(""))
//     inside <eval-dir>.
func TestApplyConfigPatch_WritesOnlyPatchedKeysAndAnchorsDefaultsToInstanceDir(t *testing.T) {
	evalDir := t.TempDir()
	cfgPath := filepath.Join(evalDir, "roboticus.toml")
	initial := `[agent]
name = "nemotron-eval"

[database]
path = "` + filepath.ToSlash(filepath.Join(evalDir, "roboticus.db")) + `"
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial config: %v", err)
	}

	patch := map[string]any{
		"channels": map[string]any{
			"telegram": map[string]any{
				"enabled": true,
			},
		},
	}
	written, err := ApplyConfigPatchAtPathWithOptions(context.Background(), nil, cfgPath, patch, ConfigPatchOptions{
		AllowAuthoritySurface:  true,
		AllowAuthorityMutation: true,
	})
	if err != nil {
		t.Fatalf("ApplyConfigPatchAtPathWithOptions: %v", err)
	}
	if written != cfgPath {
		t.Fatalf("written path = %q, want %q", written, cfgPath)
	}

	rawAfter, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read patched config: %v", err)
	}
	defaultHomeDataDir := filepath.Join(homeDir(), ".roboticus")
	if !strings.HasPrefix(evalDir, defaultHomeDataDir) && strings.Contains(string(rawAfter), defaultHomeDataDir) {
		t.Fatalf("patched config leaked default home .roboticus path %q:\n%s", defaultHomeDataDir, string(rawAfter))
	}

	// Verify the file differs ONLY in the patched top-level key ("channels") and did not
	// materialize unrelated default sections (providers_file, server, wallet, plugins, etc.).
	var tree map[string]any
	if err := toml.Unmarshal(rawAfter, &tree); err != nil {
		t.Fatalf("unmarshal patched TOML: %v", err)
	}
	wantTopKeys := map[string]bool{"agent": true, "database": true, "channels": true}
	for k := range tree {
		if !wantTopKeys[k] {
			t.Errorf("unexpected unpatched top-level key %q materialized in %s", k, cfgPath)
		}
	}
	for k := range wantTopKeys {
		if _, ok := tree[k]; !ok {
			t.Errorf("expected top-level key %q missing from %s", k, cfgPath)
		}
	}

	// Verify loaded defaults stay anchored to evalDir, never ~/.roboticus.
	reloaded, err := LoadConfigFromFile(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfigFromFile: %v", err)
	}
	checks := map[string]string{
		"providers_file":  reloaded.ProvidersFile,
		"server.log_dir":  reloaded.Server.LogDir,
		"wallet.path":     reloaded.Wallet.Path,
		"plugins.dir":     reloaded.Plugins.Dir,
		"agent.workspace": reloaded.Agent.Workspace,
		"database.path":   reloaded.Database.Path,
	}
	for field, got := range checks {
		if !strings.HasPrefix(filepath.Clean(filepath.FromSlash(got)), filepath.Clean(evalDir)) {
			t.Errorf("%s = %q, want path under instance dir %q (must not leak to %q)", field, got, evalDir, defaultHomeDataDir)
		}
	}

	// Verify ResolveDaemonLogFilePath("") follows ConfigDir() when an instance config is active.
	SetConfigFilePathOverride(cfgPath)
	t.Cleanup(func() { SetConfigFilePathOverride("") })
	if got := ResolveDaemonLogFilePath(""); !strings.HasPrefix(got, filepath.Join(evalDir, "logs")) {
		t.Errorf("ResolveDaemonLogFilePath(\"\") = %q, want under %q", got, filepath.Join(evalDir, "logs"))
	}
}
