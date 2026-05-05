package configcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
	"github.com/spf13/viper"
)

func TestConfigGetCmd_FoundKey(t *testing.T) {
	// Set a known key.
	viper.Set("test.known.key", "hello-value")
	defer viper.Set("test.known.key", nil)

	err := configGetCmd.RunE(configGetCmd, []string{"test.known.key"})
	if err != nil {
		t.Fatalf("config get with known key: %v", err)
	}
}

func TestConfigGetCmd_MissingKey(t *testing.T) {
	err := configGetCmd.RunE(configGetCmd, []string{"absolutely.nonexistent.deep.key"})
	if err == nil {
		t.Error("expected error for missing config key")
	}
}

func TestConfigValidateCmd_DefaultConfig(t *testing.T) {
	// This should work with the default config since cmdutil.LoadConfig() returns
	// DefaultConfig if viper has no overrides.
	err := configValidateCmd.RunE(configValidateCmd, nil)
	if err != nil {
		t.Fatalf("config validate: %v", err)
	}
}

func TestConfigCmd_DoesNotUseConfigAPILoopback(t *testing.T) {
	src, err := os.ReadFile("config_cmd.go")
	if err != nil {
		t.Fatalf("read config_cmd.go: %v", err)
	}
	text := string(src)
	for _, banned := range []string{
		`APIGet("/api/config`,
		`APIPut("/api/config`,
		`"/api/config/raw"`,
		`"/api/config/capabilities"`,
	} {
		if strings.Contains(text, banned) {
			t.Fatalf("config command still contains API loopback %q", banned)
		}
	}
}

func TestConfigSetUnsetWritesEffectiveConfigPath(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"old\"\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}

	oldConfig := viper.GetString("config")
	viper.Set("config", configPath)
	defer viper.Set("config", oldConfig)

	if err := configSetCmd.RunE(configSetCmd, []string{"models.primary", "new"}); err != nil {
		t.Fatalf("config set: %v", err)
	}
	tree := readConfigFixture(t, configPath)
	if got, ok := navigatePath(tree, "models.primary"); !ok || got != "new" {
		t.Fatalf("models.primary after set = %v, %v; want new, true", got, ok)
	}

	if err := configUnsetCmd.RunE(configUnsetCmd, []string{"models.primary"}); err != nil {
		t.Fatalf("config unset: %v", err)
	}
	tree = readConfigFixture(t, configPath)
	if got, ok := navigatePath(tree, "models.primary"); ok {
		t.Fatalf("models.primary after unset = %v, true; want missing", got)
	}
}

func readConfigFixture(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config fixture: %v", err)
	}
	var tree map[string]any
	if err := toml.Unmarshal(raw, &tree); err != nil {
		t.Fatalf("parse config fixture: %v", err)
	}
	return tree
}
