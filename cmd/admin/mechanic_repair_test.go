package admin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func TestRepairLocalInstallLayoutCreatesMissingDirsAndConfig(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	cfg := core.DefaultConfig()
	cfg.Agent.Workspace = filepath.Join(home, "custom-workspace")
	cfg.Plugins.Dir = filepath.Join(home, ".roboticus", "plugins")
	cfg.Server.LogDir = filepath.Join(home, ".roboticus", "logs")
	cfg.Database.Path = filepath.Join(home, ".roboticus", "roboticus.db")
	cfg.Wallet.Path = filepath.Join(home, ".roboticus", "wallet.enc")
	configPath := filepath.Join(home, ".roboticus", "roboticus.toml")

	actions, err := repairLocalInstallLayout(cfg, configPath, true)
	if err != nil {
		t.Fatalf("repairLocalInstallLayout: %v", err)
	}
	for _, path := range []string{
		filepath.Join(home, ".roboticus"),
		cfg.Agent.Workspace,
		filepath.Join(home, ".roboticus", "skills"),
		cfg.Plugins.Dir,
		cfg.Server.LogDir,
		filepath.Join(home, ".roboticus", "data"),
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("expected %s to exist: %v", path, err)
		}
		if !info.IsDir() {
			t.Fatalf("%s is not a directory", path)
		}
	}
	if _, err := os.Stat(configPath); err != nil {
		t.Fatalf("expected config file to be created: %v", err)
	}
	testutil.AssertPrivateFileMode(t, configPath)
	if !hasMechanicAction(actions, "config_file", "repaired") {
		t.Fatalf("expected repaired config_file action, got %#v", actions)
	}

	second, err := repairLocalInstallLayout(cfg, configPath, true)
	if err != nil {
		t.Fatalf("second repairLocalInstallLayout: %v", err)
	}
	if hasMechanicAction(second, "config_file", "repaired") {
		t.Fatalf("second repair should be idempotent, got %#v", second)
	}
}

func TestRepairSensitiveFilePermissionsTightensLooseFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission repair is not applicable on Windows")
	}
	home := t.TempDir()
	testutil.SetHome(t, home)

	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(home, ".roboticus", "roboticus.db")
	cfg.Wallet.Path = filepath.Join(home, ".roboticus", "wallet.enc")
	configPath := filepath.Join(home, ".roboticus", "roboticus.toml")
	for _, path := range []string{configPath, cfg.Database.Path, cfg.Wallet.Path, filepath.Join(home, ".roboticus", "keystore.enc")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	actions := repairSensitiveFilePermissions(cfg, configPath, true)
	if !hasMechanicAction(actions, "sensitive_file_permissions", "repaired") {
		t.Fatalf("expected repaired permissions action, got %#v", actions)
	}
	for _, path := range []string{configPath, cfg.Database.Path, cfg.Wallet.Path, filepath.Join(home, ".roboticus", "keystore.enc")} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", path, info.Mode().Perm())
		}
	}

	second := repairSensitiveFilePermissions(cfg, configPath, true)
	if hasMechanicAction(second, "sensitive_file_permissions", "repaired") {
		t.Fatalf("second repair should be idempotent, got %#v", second)
	}
}

func hasMechanicAction(actions []mechanicRepairAction, name, status string) bool {
	for _, action := range actions {
		if action.Name == name && action.Status == status {
			return true
		}
	}
	return false
}

func TestRepairToolchainHelpersProposesGoshInstallWithoutPrompt(t *testing.T) {
	actions := repairToolchainHelpersWithDeps(
		context.Background(),
		false,
		func(name string) (string, error) {
			if name == "go" {
				return "/usr/local/bin/go", nil
			}
			return "", errors.New("not found")
		},
		func(context.Context, string, ...string) ([]byte, error) {
			t.Fatal("non-prompted repair must not run external install command")
			return nil, nil
		},
	)
	if !hasMechanicAction(actions, "go_toolchain", "healthy") {
		t.Fatalf("expected go_toolchain healthy, got %#v", actions)
	}
	var found mechanicRepairAction
	for _, action := range actions {
		if action.Name == "gosh_scripting_engine" {
			found = action
			break
		}
	}
	if found.Status != "needs_manual_action" {
		t.Fatalf("gosh action status = %q, want needs_manual_action; actions=%#v", found.Status, actions)
	}
	if found.SuggestedCommand == "" {
		t.Fatalf("expected suggested command for missing gosh, got %#v", found)
	}
}
