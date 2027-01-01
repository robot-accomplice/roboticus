// Code organization: test file split by responsibility (~500-line cap).
package updatecmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// Update artifacts must land beside the EFFECTIVE config, not a hardcoded
// ~/.roboticus: running `roboticus update` against --config ~/.roboticus-dev
// (or ROBOTICUS_CONFIG) must never read or write another instance's
// update_state.json, providers.toml, skills/ or product-knowledge/. Hardcoding
// the default home is exactly the disease core.ConfigDir's doc comment records
// as having once written dev secrets into prod.
func TestUpdateArtifactPathsHonorConfigOverride(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	instance := filepath.Join(t.TempDir(), "dev-instance")
	if err := os.MkdirAll(instance, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(instance, "roboticus.toml")
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROBOTICUS_CONFIG", configPath)

	for name, got := range map[string]string{
		"updateStatePath":           updateStatePath(),
		"legacyUpdateStatePath":     legacyUpdateStatePath(),
		"providersLocalPath":        providersLocalPath(configPath),
		"skillsLocalDir":            skillsLocalDir(configPath),
		"productKnowledgeLocalRoot": productKnowledgeLocalRoot(),
	} {
		if !strings.HasPrefix(got, instance+string(os.PathSeparator)) {
			t.Errorf("%s = %q, want under the effective config dir %q", name, got, instance)
		}
	}
}

// The maintenance migrations rewrite the operator's LIVE config; that write must
// carry the canonical writer's discipline. The observable contract asserted here:
// a backup snapshot exists after a migration mutates the file (before the fix the
// write was a raw non-atomic os.WriteFile with no snapshot).
func TestSecurityConfigMigrationTakesBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte("[agent]\nname = \"roboticus\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applySecurityConfigMigration(path); err != nil {
		t.Fatalf("applySecurityConfigMigration: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "[security]") {
		t.Fatalf("expected [security] section to be added, got %s", after)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected a config backup snapshot before the migration rewrite (entries=%v, err=%v)", entries, err)
	}
}

// A migration runs unattended inside `roboticus update`: an operator config that
// already carries unsafe-filesystem settings (accepted when they were written)
// must not make the migration fail closed — the migration itself changes nothing
// unsafe, it only preserves what is already live. deny_on_empty_allowlist=false
// is exactly what the writer's unsafe guard flags, so this pins the ConfirmUnsafe
// routing: without it, the legacy-key removal below would refuse to write.
func TestRemovedLegacyConfigMigrationToleratesExistingUnsafeSettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	before := "[security]\nallowed_models = [\"gpt-4\"]\ndeny_on_empty_allowlist = false\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyRemovedLegacyConfigMigration(path); err != nil {
		t.Fatalf("migration must tolerate pre-existing unsafe settings, got: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "allowed_models") {
		t.Fatalf("expected allowed_models removed, got %s", after)
	}
}

// A RELATIVE --config / ROBOTICUS_CONFIG must still yield absolute artifact
// paths anchored at the config's directory: EffectiveConfigPath returns the
// path as typed, and filepath.Dir of "roboticus.toml" is "." — artifacts would
// scatter into whatever CWD the update happens to run from.
func TestUpdateArtifactPathsAbsoluteUnderRelativeConfigOverride(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)

	instance := t.TempDir()
	if err := os.WriteFile(filepath.Join(instance, "roboticus.toml"), []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(instance)
	t.Setenv("ROBOTICUS_CONFIG", "roboticus.toml")

	got := updateStatePath()
	if !filepath.IsAbs(got) {
		t.Fatalf("updateStatePath = %q, want absolute", got)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Dir(got))
	if err != nil {
		t.Fatal(err)
	}
	wantDir, err := filepath.EvalSymlinks(instance)
	if err != nil {
		t.Fatal(err)
	}
	if resolved != wantDir {
		t.Fatalf("updateStatePath dir = %q, want the config's dir %q", resolved, wantDir)
	}
}

// The heal migration durably repairs the lowercase "external" an earlier updater
// wrote (the loader only self-heals it in memory, WARNing on every boot), and it
// must run cleanly through the canonical writer's validation. Idempotent: a
// second pass finds a settable value and changes nothing.
func TestThreatCeilingHealMigrationRepairsBrickedValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	before := "[security]\ndeny_on_empty_allowlist = true\nthreat_caution_ceiling = \"external\"\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyThreatCeilingHealMigration(path); err != nil {
		t.Fatalf("applyThreatCeilingHealMigration: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "threat_caution_ceiling = \"External\"") {
		t.Fatalf("expected healed canonical ceiling, got %s", after)
	}
	if err := applyThreatCeilingHealMigration(path); err != nil {
		t.Fatalf("second pass must be a no-op, got: %v", err)
	}
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(after) {
		t.Fatalf("heal migration is not idempotent:\nfirst  %q\nsecond %q", after, again)
	}
}
