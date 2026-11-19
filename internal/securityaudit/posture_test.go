package securityaudit

import (
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/core"
)

// testKeystore returns an unlocked in-memory keystore that holds the named secrets.
func testKeystore(t *testing.T, names ...string) *core.Keystore {
	t.Helper()
	ks, err := core.OpenKeystore(core.KeystoreConfig{Passphrase: "test"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	for _, n := range names {
		if err := ks.Set(n, "value"); err != nil {
			t.Fatalf("set %s: %v", n, err)
		}
	}
	return ks
}

// TestAuditPosture_SandboxAndRateLimit pins the two posture warnings #18 is about: with
// sandbox + rate-limiting disabled they must surface as warnings; with both enabled (and a
// stored provider key, approvals on, no wallet) the posture is clean.
func TestAuditPosture_SandboxAndRateLimit(t *testing.T) {
	noWallet := filepath.Join(t.TempDir(), "no-wallet.json") // nonexistent -> wallet check skipped, no prod read
	ks := testKeystore(t, "r")

	var off core.Config
	off.Providers = map[string]core.ProviderConfig{"x": {APIKeyRef: "r"}}
	off.Wallet.Path = noWallet
	got := AuditPosture(off, "", ks)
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
	on.Approvals.Enabled = true
	if n := CountIssues(AuditPosture(on, "", ks)); n != 0 {
		t.Errorf("clean posture must have 0 issues, got %d: %+v", n, AuditPosture(on, "", ks))
	}
}

// TestAuditPosture_ProviderKeyMustResolve pins KOP-343: a key REF is not a key. The audit
// once reported "present" for any api_key_ref, so a provider whose secret was never stored
// passed the audit and then failed every request at runtime.
func TestAuditPosture_ProviderKeyMustResolve(t *testing.T) {
	cfg := core.Config{Providers: map[string]core.ProviderConfig{
		"remote": {APIKeyRef: "remote_ref"},
		"local":  {IsLocal: true},
	}}

	f := findCheck(AuditPosture(cfg, "", testKeystore(t)), "Provider API keys")
	if f.Level != LevelWarn || !strings.Contains(f.Detail, "remote") || strings.Contains(f.Detail, "local") {
		t.Errorf("a ref with no stored secret must warn and name only that provider, got %+v", f)
	}

	f = findCheck(AuditPosture(cfg, "", testKeystore(t, "remote_ref")), "Provider API keys")
	if f.Level != LevelOK {
		t.Errorf("a stored secret plus a local provider must be OK, got %+v", f)
	}

	f = findCheck(AuditPosture(cfg, "", nil), "Provider API keys")
	if f.Level != LevelWarn || !strings.Contains(f.Detail, "keystore unavailable") {
		t.Errorf("no keystore must warn that keys cannot be verified, got %+v", f)
	}
}

// TestAuditPosture_ApprovalsDisabledIsAnIssue pins KOP-343: with approvals off, a gated
// tool runs without an operator decision, so the audit must count it as an issue.
func TestAuditPosture_ApprovalsDisabledIsAnIssue(t *testing.T) {
	var cfg core.Config
	if f := findCheck(AuditPosture(cfg, "", nil), "Approval workflow"); f.Level != LevelWarn {
		t.Errorf("approvals disabled must warn, got %+v", f)
	}
	cfg.Approvals.Enabled = true
	if f := findCheck(AuditPosture(cfg, "", nil), "Approval workflow"); f.Level != LevelOK {
		t.Errorf("approvals enabled must be OK, got %+v", f)
	}
}

func findCheck(fs []Finding, check string) Finding {
	for _, f := range fs {
		if f.Check == check {
			return f
		}
	}
	return Finding{}
}

func hasWarn(fs []Finding, check string) bool {
	return findCheck(fs, check).Level == LevelWarn
}
