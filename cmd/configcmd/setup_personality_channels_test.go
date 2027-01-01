package configcmd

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

func setupIsolatedSetupDir(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	testutil.SetHome(t, dir)
	cfgPath := filepath.Join(dir, "roboticus.toml")
	wsDir := filepath.Join(dir, "workspace")
	cfg := core.DefaultConfig()
	cfg.ProvidersFile = ""
	cfg.Agent.Workspace = wsDir
	cfg.Database.Path = filepath.Join(dir, "state.db")
	raw, err := toml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	core.SetConfigFilePathOverride(cfgPath)
	viper.SetConfigFile(cfgPath)
	t.Cleanup(func() {
		core.SetConfigFilePathOverride("")
		viper.Reset()
	})
	t.Setenv("ROBOTICUS_CONFIG", cfgPath)
	return cfgPath, wsDir
}

// TestRunPersonalityWizard_WritesAllFourFilesAndPassesStrictCheck verifies KOP-389:
// the personality wizard writes OS, FIRMWARE, OPERATOR, and DIRECTIVES, all four
// pass CheckPersonalityFiles with zero unknown keys, and restart guidance is printed.
func TestRunPersonalityWizard_WritesAllFourFilesAndPassesStrictCheck(t *testing.T) {
	_, wsDir := setupIsolatedSetupDir(t)

	in := strings.NewReader(strings.Join([]string{
		"Duncan",            // agent name
		"casual",            // formality
		"initiative",        // proactiveness
		"developer",         // domain
		"Never email press", // boundaries
		"Jon Machen",        // operator name
		"Founder",           // operator role
		"Asia/Dubai",        // timezone
		"jon@example.com",   // email
		"work",              // email label
		"Ship v1.7, Keep CI green",
		"Concise updates",
	}, "\n") + "\n")

	var out, errOut bytes.Buffer
	if err := runPersonalityWizard(in, &out, &errOut); err != nil {
		t.Fatalf("runPersonalityWizard: %v", err)
	}

	for _, name := range []string{"OS.toml", "FIRMWARE.toml", "OPERATOR.toml", "DIRECTIVES.toml"} {
		if _, err := os.Stat(filepath.Join(wsDir, name)); err != nil {
			t.Fatalf("expected %s to be written: %v", name, err)
		}
	}

	findings, err := core.CheckPersonalityFiles(wsDir, "OS.toml", "FIRMWARE.toml", "OPERATOR.toml", "DIRECTIVES.toml")
	if err != nil {
		t.Fatalf("CheckPersonalityFiles: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected 0 unknown/misplaced keys, got %v", findings)
	}

	op, err := core.LoadOperatorConfig(wsDir, "OPERATOR.toml")
	if err != nil {
		t.Fatalf("LoadOperatorConfig: %v", err)
	}
	if op.Identity.Name != "Jon Machen" || len(op.Identity.Emails) != 1 || op.Identity.Emails[0].Address != "jon@example.com" {
		t.Fatalf("unexpected OPERATOR.toml content: %+v", op)
	}

	dirCfg, err := core.LoadDirectivesConfig(wsDir, "DIRECTIVES.toml")
	if err != nil {
		t.Fatalf("LoadDirectivesConfig: %v", err)
	}
	if len(dirCfg.Priorities) != 2 || dirCfg.Integrations.Workflow != "Concise updates" {
		t.Fatalf("unexpected DIRECTIVES.toml content: %+v", dirCfg)
	}

	if !strings.Contains(out.String(), "Restart the daemon") {
		t.Fatalf("expected restart notice in output, got: %s", out.String())
	}
}

// TestRunGuidedChannelSetup_ConnectsTelegramAndEmailAndReportsStatus verifies KOP-392:
// guided setup connects Telegram and Gmail with no hand-edits to roboticus.toml and
// prints final channel status.
func TestRunGuidedChannelSetup_ConnectsTelegramAndEmailAndReportsStatus(t *testing.T) {
	setupIsolatedSetupDir(t)

	in := strings.NewReader(strings.Join([]string{
		"telegram,email",  // channels to connect
		"tg-secret-token", // telegram token
		"1000000001",      // telegram allowed chat id
		"gmail",           // email preset
		"duncan@example.com",
		"", // from_address default
		"jon@example.com",
		"mx.google.com",
		"password",
		"gmail-app-password",
	}, "\n") + "\n")

	var out bytes.Buffer
	if err := runGuidedChannelSetup(context.Background(), in, &out); err != nil {
		t.Fatalf("runGuidedChannelSetup: %v", err)
	}

	loaded, err := cmdutil.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Channels.Telegram == nil || !loaded.Channels.Telegram.Enabled {
		t.Fatalf("telegram not enabled: %+v", loaded.Channels.Telegram)
	}
	if loaded.Channels.Email == nil || !loaded.Channels.Email.Enabled || loaded.Channels.Email.AuthservID != "mx.google.com" {
		t.Fatalf("email not configured: %+v", loaded.Channels.Email)
	}
	if !strings.Contains(out.String(), "Channel status:") {
		t.Fatalf("expected final channel status report in output, got: %s", out.String())
	}
}
