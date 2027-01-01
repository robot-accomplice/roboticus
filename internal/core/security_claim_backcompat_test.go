package core

import (
	"os"
	"path/filepath"
	"testing"
)

// TestBackCompat_LegacyCreatorConfigStillLoadsAndValidates proves that an
// existing roboticus.toml carrying the pre-rename legacy value
// trusted_authority = "Creator" (the old name for the top human authority)
// still loads and passes validation after the Creator -> Operator rename.
// The authority config strings are validated-but-not-runtime-mapped, so the
// load+validate path must remain tolerant of the legacy spelling; otherwise an
// operator upgrading the binary would have their existing config rejected.
func TestBackCompat_LegacyCreatorConfigStillLoadsAndValidates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	legacy := `
[security]
allowlist_authority = "Peer"
trusted_authority = "Creator"
api_authority = "Creator"
`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("legacy Creator config must still load: %v", err)
	}
	if cfg.Security.TrustedAuthority != "Creator" || cfg.Security.APIAuthority != "Creator" {
		t.Fatalf("legacy string should round-trip verbatim, got trusted=%q api=%q",
			cfg.Security.TrustedAuthority, cfg.Security.APIAuthority)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("legacy Creator config must still pass validation: %v", err)
	}
}

// TestBackCompat_TopAuthorityResolvesToOperator pins the runtime guarantee: the
// top human authority granted to a trusted sender, an API caller, and the
// operator identity is AuthorityOperator (the renamed AuthorityCreator). The
// resolver uses DefaultClaimSecurityConfig, so a legacy "Creator" config string
// is irrelevant to the resolved level — the top authority is always Operator.
func TestBackCompat_TopAuthorityResolvesToOperator(t *testing.T) {
	sec := DefaultClaimSecurityConfig()

	// Trusted sender → top authority.
	trusted := ResolveChannelClaim(&ChannelClaimContext{
		SenderID: "owner", ChatID: "owner", Channel: "telegram",
		TrustedSenderIDs: []string{"owner"},
	}, sec)
	if trusted.Authority != AuthorityOperator {
		t.Errorf("trusted sender should resolve to Operator (top), got %v", trusted.Authority)
	}

	// API caller configured with the legacy top name → top authority. The API no longer ships at
	// the top (its default is Peer), so the back-compat guarantee is about the legacy STRING: an
	// install that wrote api_authority = "Creator" keeps Operator after the rename.
	legacy := DefaultConfig()
	legacy.Security.APIAuthority = "Creator"
	api := ResolveAPIClaim(false, "api", ClaimSecurityConfigFromConfig(&legacy))
	if api.Authority != AuthorityOperator {
		t.Errorf("API caller configured as \"Creator\" should resolve to Operator (top), got %v", api.Authority)
	}
}
