package configcmd

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"roboticus/cmd/internal/testhelp"

	toml "github.com/pelletier/go-toml/v2"
)

func TestConfigGetCmd_FoundKey(t *testing.T) {
	// Set a known key.
	testhelp.SetViper(t, "test.known.key", "hello-value")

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
	testhelp.SetViper(t, "test.known.key", "hello-value")

	callCount := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		http.Error(w, "forbidden API loopback", http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := configGetCmd.RunE(configGetCmd, []string{"test.known.key"}); err != nil {
		t.Fatalf("config get local path: %v", err)
	}
	if err := configValidateCmd.RunE(configValidateCmd, nil); err != nil {
		t.Fatalf("config validate local path: %v", err)
	}
	if callCount != 0 {
		t.Fatalf("config commands must not call API loopback; got %d call(s)", callCount)
	}
}

func TestConfigSetUnsetWritesEffectiveConfigPath(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"old\"\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}

	testhelp.SetViper(t, "config", configPath)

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

func TestConfigSet_AgencyAuthorityMutationRequiresConfirmation(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[agency]\nenabled = false\nagency_level = \"disabled\"\nautonomy_level = \"always_ask\"\ncadence_minutes = 240\nmax_concurrent_tasks = 1\nnotification_policy = \"every_action\"\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}

	testhelp.SetViper(t, "config", configPath)
	if err := configSetCmd.Flags().Set("confirm-authority", "false"); err != nil {
		t.Fatalf("reset confirm-authority: %v", err)
	}

	if err := configSetCmd.RunE(configSetCmd, []string{"agency.agency_level", "aggressive"}); err == nil {
		t.Fatal("config set agency.agency_level without authority confirmation succeeded")
	}

	if err := configSetCmd.Flags().Set("confirm-authority", "true"); err != nil {
		t.Fatalf("set confirm-authority: %v", err)
	}
	defer func() {
		_ = configSetCmd.Flags().Set("confirm-authority", "false")
	}()
	if err := configSetCmd.RunE(configSetCmd, []string{"agency.agency_level", "aggressive"}); err != nil {
		t.Fatalf("config set with confirm-authority: %v", err)
	}
	tree := readConfigFixture(t, configPath)
	if got, ok := navigatePath(tree, "agency.agency_level"); !ok || got != "aggressive" {
		t.Fatalf("agency.agency_level after set = %v, %v; want aggressive, true", got, ok)
	}
}

func TestConfigSet_ParsesTOMLArrayLiteral(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[channels.email]\nallowed_senders = [\"old@example.com\"]\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}

	testhelp.SetViper(t, "config", configPath)

	if err := configSetCmd.RunE(configSetCmd, []string{"channels.email.allowed_senders", "[]"}); err != nil {
		t.Fatalf("config set array: %v", err)
	}
	tree := readConfigFixture(t, configPath)
	got, ok := navigatePath(tree, "channels.email.allowed_senders")
	if !ok {
		t.Fatalf("allowed_senders missing after set")
	}
	values, ok := got.([]any)
	if !ok {
		t.Fatalf("allowed_senders = %#v, want array", got)
	}
	if len(values) != 0 {
		t.Fatalf("allowed_senders length = %d, want 0", len(values))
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
