package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// TestRenameAgent_UpdatesConfigAndAllPersonalityFiles verifies KOP-389:
// `roboticus agent rename <name>` updates roboticus.toml and all four personality files
// cleanly, passes strict personality validation, and prints restart guidance.
func TestRenameAgent_UpdatesConfigAndAllPersonalityFiles(t *testing.T) {
	dir := t.TempDir()
	testutil.SetHome(t, dir)
	cfgPath := filepath.Join(dir, "roboticus.toml")
	wsDir := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	cfg := core.DefaultConfig()
	cfg.ProvidersFile = ""
	cfg.Agent.Name = "Sasha"
	cfg.Agent.Workspace = wsDir
	cfg.Database.Path = filepath.Join(dir, "state.db")
	raw, err := toml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	files := map[string]string{
		"OS.toml":         core.GenerateOsTOML("Sasha", "balanced", "suggest", "general"),
		"FIRMWARE.toml":   "[[rules]]\nrule_type = \"must\"\nrule = \"Sasha must disclose uncertainty.\"\n",
		"OPERATOR.toml":   "context = \"Sasha assists Jon.\"\n\n[identity]\nname = \"Jon\"\n",
		"DIRECTIVES.toml": "context = \"Sasha manages inbox triage.\"\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(wsDir, name), []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	prev := core.ConfigFilePath()
	core.SetConfigFilePathOverride(cfgPath)
	viper.SetConfigFile(cfgPath)
	t.Cleanup(func() {
		core.SetConfigFilePathOverride(prev)
		viper.Reset()
	})
	t.Setenv("ROBOTICUS_CONFIG", cfgPath)

	var out bytes.Buffer
	if err := renameAgent(context.Background(), "Duncan Idaho", &out); err != nil {
		t.Fatalf("renameAgent: %v", err)
	}

	loaded, err := cmdutil.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Agent.Name != "Duncan Idaho" {
		t.Fatalf("agent.name = %q, want %q", loaded.Agent.Name, "Duncan Idaho")
	}

	for name := range files {
		data, err := os.ReadFile(filepath.Join(wsDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(data)
		if strings.Contains(text, "Sasha") {
			t.Errorf("%s still contains old name Sasha: %s", name, text)
		}
		if !strings.Contains(text, "Duncan Idaho") {
			t.Errorf("%s missing new name Duncan Idaho: %s", name, text)
		}
	}

	findings, err := core.CheckPersonalityFiles(wsDir, "OS.toml", "FIRMWARE.toml", "OPERATOR.toml", "DIRECTIVES.toml")
	if err != nil {
		t.Fatalf("CheckPersonalityFiles: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected 0 personality validation findings, got %v", findings)
	}
	if !strings.Contains(out.String(), "Restart the daemon") {
		t.Fatalf("expected restart guidance, got: %s", out.String())
	}
}
