package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestApplyConfigPatch_WalletSectionPersists proves the wallet section now persists
// through config.patch. The dashboard previously stripped `wallet` from the patch
// (treating it as immutable), so wallet edits silently vanished; the section is now
// sent like any other and must round-trip to disk. The dashboard always sends the
// full section, so this also confirms sibling fields survive the shallow merge.
func TestApplyConfigPatch_WalletSectionPersists(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t)

	patch := map[string]any{
		"wallet": map[string]any{
			"chain_id":             uint64(1),
			"rpc_url":              "https://eth.example/rpc",
			"usdc_address":         "0xUSDC",
			"balance_poll_seconds": 30,
		},
	}
	path, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthoritySurface: true})
	if err != nil {
		t.Fatalf("apply wallet patch: %v", err)
	}
	loaded, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Wallet.ChainID != 1 {
		t.Fatalf("chain_id = %d, want 1 (wallet edit did not persist)", loaded.Wallet.ChainID)
	}
	if loaded.Wallet.RPCURL != "https://eth.example/rpc" {
		t.Fatalf("rpc_url = %q, want persisted value", loaded.Wallet.RPCURL)
	}
	if loaded.Wallet.USDCAddress != "0xUSDC" {
		t.Fatalf("usdc_address = %q, want persisted", loaded.Wallet.USDCAddress)
	}
}

func TestApplyConfigPatch_UnsafeFailOpenRequiresConfirmation(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t)

	patch := map[string]any{
		"security": map[string]any{
			"filesystem": map[string]any{
				"deny_on_empty_allowlist": false,
			},
		},
	}

	_, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{AllowAuthoritySurface: true})
	var unsafeErr *UnsafeConfigChangeError
	if !errors.As(err, &unsafeErr) {
		t.Fatalf("err = %v, want UnsafeConfigChangeError", err)
	}
	if len(unsafeErr.Warnings) == 0 || !strings.Contains(unsafeErr.Warnings[0], "deny_on_empty_allowlist=false") {
		t.Fatalf("warnings = %#v, want fail-open warning", unsafeErr.Warnings)
	}

	path, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthoritySurface: true})
	if err != nil {
		t.Fatalf("confirmed patch: %v", err)
	}
	loaded, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load confirmed config: %v", err)
	}
	if loaded.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatal("deny_on_empty_allowlist = true, want confirmed fail-open false")
	}
}

func TestApplyConfigPatch_LegacyFailOpenPathRequiresConfirmationAndMapsToFilesystem(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t)

	patch := map[string]any{
		"security": map[string]any{
			"deny_on_empty_allowlist": false,
		},
	}

	_, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{AllowAuthoritySurface: true})
	var unsafeErr *UnsafeConfigChangeError
	if !errors.As(err, &unsafeErr) {
		t.Fatalf("err = %v, want UnsafeConfigChangeError", err)
	}

	path, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthoritySurface: true})
	if err != nil {
		t.Fatalf("confirmed legacy patch: %v", err)
	}
	loaded, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load confirmed config: %v", err)
	}
	if loaded.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatal("legacy deny_on_empty_allowlist did not map to security.filesystem")
	}
}

func TestApplyConfigPatch_AgencyAuthorityMutationRequiresAuthoritySurface(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t)

	patch := map[string]any{
		"agency": map[string]any{
			"enabled":                 true,
			"agency_level":            AgencyLevelAggressive,
			"autonomy_level":          AutonomyLevelNeverAsk,
			"cadence_minutes":         5,
			"max_concurrent_tasks":    4,
			"cloud_token_daily_limit": 10000,
			"allowed_scopes":          []string{"scheduler", "tasks", "memory"},
			"allowed_action_classes":  []string{"observe", "summarize", "diagnose", "queue_scheduler_job"},
			"notification_policy":     AgencyNotificationSilentAudit,
		},
	}

	_, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthoritySurface: true})
	var authorityErr *AuthorityConfigChangeError
	if !errors.As(err, &authorityErr) {
		t.Fatalf("err = %v, want AuthorityConfigChangeError", err)
	}
	if len(authorityErr.Warnings) < 3 {
		t.Fatalf("warnings = %#v, want multiple authority warnings", authorityErr.Warnings)
	}

	path, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{
		ConfirmUnsafe:          true,
		AllowAuthorityMutation: true,
	})
	if err != nil {
		t.Fatalf("confirmed authority patch: %v", err)
	}
	loaded, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("load confirmed config: %v", err)
	}
	if !loaded.Agency.Enabled || loaded.Agency.AutonomyLevel != AutonomyLevelNeverAsk {
		t.Fatalf("authority patch not applied: %#v", loaded.Agency)
	}
	if loaded.Agency.CloudTokenDailyLimit != 10000 {
		t.Fatalf("cloud token daily limit = %d, want 10000", loaded.Agency.CloudTokenDailyLimit)
	}
}

func TestApplyConfigPatch_AgencyCloudTokenBudgetIncreaseRequiresAuthoritySurface(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t)

	patch := map[string]any{
		"agency": map[string]any{
			"cloud_token_daily_limit": 1,
		},
	}

	_, err := ApplyConfigPatchWithOptions(context.Background(), nil, patch, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthoritySurface: true})
	var authorityErr *AuthorityConfigChangeError
	if !errors.As(err, &authorityErr) {
		t.Fatalf("err = %v, want AuthorityConfigChangeError", err)
	}
	if len(authorityErr.Warnings) != 1 || !strings.Contains(authorityErr.Warnings[0], "cloud_token_daily_limit") {
		t.Fatalf("warnings = %#v, want cloud token budget warning", authorityErr.Warnings)
	}
}

func TestApplyConfigSectionRejectsUnknownSection(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t)

	_, err := ApplyConfigSectionAtPath(context.Background(), nil, ConfigFilePath(), "unknown_section", map[string]any{}, ConfigPatchOptions{})
	var sectionErr *InvalidConfigSectionError
	if !errors.As(err, &sectionErr) {
		t.Fatalf("err = %v, want InvalidConfigSectionError", err)
	}
	if sectionErr.Section != "unknown_section" {
		t.Fatalf("section = %q, want unknown_section", sectionErr.Section)
	}
}

func TestWriteConfigRaw_AgencyAuthorityMutationRequiresAuthoritySurface(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t)

	raw := []byte("[agency]\nenabled = true\nagency_level = \"aggressive\"\nautonomy_level = \"never_ask_not_recommended\"\ncadence_minutes = 5\nmax_concurrent_tasks = 4\nallowed_scopes = [\"scheduler\", \"tasks\", \"memory\", \"vault\"]\nallowed_action_classes = [\"observe\", \"summarize\", \"diagnose\", \"queue_scheduler_job\"]\nnotification_policy = \"silent_audit\"\n")
	_, err := WriteConfigRawWithOptions(raw, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthoritySurface: true})
	var authorityErr *AuthorityConfigChangeError
	if !errors.As(err, &authorityErr) {
		t.Fatalf("err = %v, want AuthorityConfigChangeError", err)
	}
	if len(authorityErr.Warnings) == 0 {
		t.Fatalf("warnings should not be empty")
	}
}

func TestWriteConfigRaw_UnsafeFailOpenRequiresConfirmation(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)

	raw := []byte("[security.filesystem]\ndeny_on_empty_allowlist = false\n")
	_, err := WriteConfigRawWithOptions(raw, ConfigPatchOptions{AllowAuthoritySurface: true})
	var unsafeErr *UnsafeConfigChangeError
	if !errors.As(err, &unsafeErr) {
		t.Fatalf("err = %v, want UnsafeConfigChangeError", err)
	}

	path, err := WriteConfigRawWithOptions(raw, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthoritySurface: true})
	if err != nil {
		t.Fatalf("confirmed raw write: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("confirmed raw config not written: %v", err)
	}
}

// α: a type-invalid raw config must be REJECTED before write, not written exit-0 and
// left to brick the NEXT load. The raw path used to skip Validate() entirely.
func TestWriteConfigRaw_RejectsInvalidWithoutBricking(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t) // a valid baseline on disk

	bad := []byte("models = \"notatable\"\n") // a scalar where a [models] table belongs
	if _, err := WriteConfigRawWithOptions(bad, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthorityMutation: true}); err == nil {
		t.Fatal("type-invalid raw config was accepted (exit-0); must be REJECTED before write")
	}
	// The pre-existing valid config must still load — the install is not bricked.
	if _, err := LoadConfigFromFile(ConfigFilePath()); err != nil {
		t.Fatalf("install bricked: prior valid config no longer loads: %v", err)
	}
}

// δ: a raw config that places a table where a scalar belongs (e.g. models.primary as a
// table, which a dotted `config set` could produce) must return an error, never PANIC
// the decoder. The fix recovers the go-toml panic into a rejection.
func TestWriteConfigRaw_TableForScalarReturnsErrorNotPanic(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	writeDefaultConfigForServiceTest(t)

	bad := []byte("[models.primary]\nname = \"oops\"\n") // primary is a string, not a table
	_, err := WriteConfigRawWithOptions(bad, ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthorityMutation: true})
	if err == nil {
		t.Fatal("table-for-scalar raw config was accepted; must be rejected")
	}
}

func writeDefaultConfigForServiceTest(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(ConfigDir(), 0o755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	data, err := MarshalTOML(ptr(DefaultConfig()))
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ConfigDir(), "roboticus.toml"), data, 0o644); err != nil {
		t.Fatalf("write default config: %v", err)
	}
}

func ptr[T any](v T) *T {
	return &v
}

func TestSplitConfigArrayString(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{"trims and drops empties", "  a \n\n b \n", []string{"a", "b"}},
		{"all whitespace yields empty slice", "  \n  \n", []string{}},
		{"single entry", "only", []string{"only"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitConfigArrayString(tc.in)
			// Must be non-nil so the dashboard receives [] not null.
			if got == nil {
				t.Fatalf("splitConfigArrayString(%q) = nil, want non-nil slice", tc.in)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("splitConfigArrayString(%q) = %v, want %v", tc.in, got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("splitConfigArrayString(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
				}
			}
		})
	}
}
