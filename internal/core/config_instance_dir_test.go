package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// KOP-490: running a config-mutating command (such as `kopos channels connect telegram`)
// against a separate instance via `-c <eval-dir>/kopos.toml` must anchor all unset
// instance-owned paths (providers_file, server.log_dir, wallet.path, plugins.dir,
// agent.workspace, database.path) to <eval-dir> rather than rewriting them to ~/.kopos.
func TestApplyConfigPatch_AnchorsDefaultsToInstanceDir(t *testing.T) {
	evalDir := t.TempDir()
	cfgPath := filepath.Join(evalDir, "kopos.toml")
	initial := `[agent]
name = "nemotron-eval"

[database]
path = "` + filepath.ToSlash(filepath.Join(evalDir, "kopos.db")) + `"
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

	reloaded, err := LoadConfigFromFile(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfigFromFile: %v", err)
	}

	defaultHomeDataDir := filepath.Join(homeDir(), ".kopos")
	checks := map[string]string{
		"providers_file":  reloaded.ProvidersFile,
		"server.log_dir":  reloaded.Server.LogDir,
		"wallet.path":     reloaded.Wallet.Path,
		"plugins.dir":     reloaded.Plugins.Dir,
		"agent.workspace": reloaded.Agent.Workspace,
		"database.path":   reloaded.Database.Path,
	}
	for field, got := range checks {
		if !strings.HasPrefix(got, evalDir) {
			t.Errorf("%s = %q, want path under instance dir %q (must not leak to %q)", field, got, evalDir, defaultHomeDataDir)
		}
		if strings.HasPrefix(got, defaultHomeDataDir) && !strings.HasPrefix(evalDir, defaultHomeDataDir) {
			t.Errorf("%s = %q leaked into default ~/.kopos dir %q", field, got, defaultHomeDataDir)
		}
	}
}
