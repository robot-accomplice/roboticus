package securityaudit

import (
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// TestAuditPosture_SandboxAndRateLimit pins the two posture warnings #18 is about: with
// sandbox + rate-limiting disabled they must surface as warnings; with both enabled (and a
// provider key present, no wallet) the posture is clean.
func TestAuditPosture_SandboxAndRateLimit(t *testing.T) {
	noWallet := filepath.Join(t.TempDir(), "no-wallet.json") // nonexistent -> wallet check skipped, no prod read

	var off core.Config
	off.Providers = map[string]core.ProviderConfig{"x": {APIKeyRef: "r"}}
	off.Wallet.Path = noWallet
	got := AuditPosture(off, "")
	if !hasWarn(got, "Sandbox") {
		t.Errorf("sandbox disabled must warn, got %+v", got)
	}
	if !hasWarn(got, "Rate limiting") {
		t.Errorf("rate limiting disabled must warn, got %+v", got)
	}

	var on core.Config
	on.Providers = map[string]core.ProviderConfig{"x": {APIKeyRef: "r"}}
	on.Wallet.Path = noWallet
	on.Sandbox.Enabled = true
	on.RateLimit.Enabled = true
	if n := CountIssues(AuditPosture(on, "")); n != 0 {
		t.Errorf("clean posture must have 0 issues, got %d: %+v", n, AuditPosture(on, ""))
	}
}

func hasWarn(fs []Finding, check string) bool {
	for _, f := range fs {
		if f.Check == check && f.Level == LevelWarn {
			return true
		}
	}
	return false
}
