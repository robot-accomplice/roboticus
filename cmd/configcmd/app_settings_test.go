package configcmd

import (
	"bufio"
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/configstate"
	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
)

func testSettingsEnv(t *testing.T) *appSettingEnv {
	t.Helper()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(t.TempDir(), "ks.enc"), Passphrase: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	return &appSettingEnv{
		store: testutil.TempStore(t),
		ks:    ks,
		actor: "tester",
		decls: []configstate.AppSettingDecl{
			{Key: "linear.team_id", Type: configstate.SettingTypeString, Description: "Linear team", Feature: "linear_sync"},
			{Key: "linear.api_key", Type: configstate.SettingTypeSecret, Description: "Linear key", Feature: "linear_sync"},
			{Key: "digest.hour", Type: configstate.SettingTypeInt, Description: "Digest hour", Feature: "digest"},
		},
	}
}

func countAudit(t *testing.T, env *appSettingEnv, key string) int {
	t.Helper()
	var n int
	if err := env.store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM setting_audit WHERE key = ?`, key).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSetAppSettingCLI_UnknownKeyNamesDeclaredKeys(t *testing.T) {
	env := testSettingsEnv(t)
	err := env.set(context.Background(), "nope", "v", sourceCLIConfig)
	if err == nil || !strings.Contains(err.Error(), "linear.team_id") {
		t.Fatalf("unknown key must be refused and list declared keys, got %v", err)
	}
}

func TestSetAppSettingCLI_WritesAuditWithCLISource(t *testing.T) {
	env := testSettingsEnv(t)
	if err := env.set(context.Background(), "linear.team_id", "T1", sourceCLIConfig); err != nil {
		t.Fatal(err)
	}
	var actor, source string
	if err := env.store.QueryRowContext(context.Background(),
		`SELECT actor, source FROM setting_audit WHERE key = 'linear.team_id'`).Scan(&actor, &source); err != nil {
		t.Fatal(err)
	}
	if actor != "tester" || source != sourceCLIConfig {
		t.Fatalf("audit actor/source = %q/%q", actor, source)
	}
}

// --stdin keeps a secret out of argv and shell history; the trailing newline is not part of the value.
func TestReadSettingValue_StdinTrimsNewline(t *testing.T) {
	got, err := readSettingValue("", true, strings.NewReader("s3cret\n"))
	if err != nil || got != "s3cret" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestReadSettingValue_RequiresExactlyOneSource(t *testing.T) {
	if _, err := readSettingValue("x", true, strings.NewReader("y")); err == nil {
		t.Fatal("both an argument and --stdin must be refused")
	}
	if _, err := readSettingValue("", false, strings.NewReader("")); err == nil {
		t.Fatal("neither an argument nor --stdin must be refused")
	}
}

// Setup asks only for unset settings, hides secret input, allows skipping, and says which features stay blocked.
func TestPromptUnsetAppSettings_AsksSkipsAndNamesBlockedFeatures(t *testing.T) {
	env := testSettingsEnv(t)
	ctx := context.Background()
	if err := env.set(ctx, "linear.team_id", "T1", sourceCLIConfig); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	secretAsked := 0
	readSecret := func() (string, error) { secretAsked++; return "k-123", nil }
	// linear.team_id is already set so it is not asked. The first answer goes to linear.api_key's
	// neighbour: digest.hour is skipped with an empty line.
	scanner := bufio.NewScanner(strings.NewReader("\n"))
	if err := env.promptUnset(ctx, scanner, &out, readSecret); err != nil {
		t.Fatal(err)
	}
	if secretAsked != 1 {
		t.Fatalf("secret reader used %d times, want 1", secretAsked)
	}
	if strings.Contains(out.String(), "linear.team_id") && strings.Contains(out.String(), "Linear team") {
		t.Fatalf("an already-set setting was asked again:\n%s", out.String())
	}
	if strings.Contains(out.String(), "k-123") {
		t.Fatalf("secret value echoed:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "digest") || !strings.Contains(out.String(), "digest.hour") {
		t.Fatalf("skipped setting must leave its feature named as blocked:\n%s", out.String())
	}
	if strings.Contains(out.String(), "linear_sync") && strings.Contains(out.String(), "still blocked: linear_sync") {
		t.Fatalf("linear_sync is fully set and must not be reported blocked:\n%s", out.String())
	}
	if countAudit(t, env, "linear.api_key") != 1 || countAudit(t, env, "digest.hour") != 0 {
		t.Fatal("audit rows must exist only for settings actually set")
	}
}

func TestPromptUnsetAppSettings_BadValueDoesNotSetAndSetupContinues(t *testing.T) {
	env := testSettingsEnv(t)
	env.decls = env.decls[2:] // only digest.hour (int)
	var out bytes.Buffer
	scanner := bufio.NewScanner(strings.NewReader("not-a-number\n"))
	if err := env.promptUnset(context.Background(), scanner, &out, nil); err != nil {
		t.Fatalf("a bad value must not abort setup: %v", err)
	}
	if countAudit(t, env, "digest.hour") != 0 {
		t.Fatal("bad int was stored")
	}
	if !strings.Contains(out.String(), "digest.hour") {
		t.Fatalf("output must report the still-blocked setting:\n%s", out.String())
	}
}
