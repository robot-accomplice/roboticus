package securityaudit

import (
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

// testKeystore returns an unlocked in-memory keystore that holds the named secrets.
func testKeystore(t *testing.T, names ...string) *keystore.Keystore {
	t.Helper()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Passphrase: "test"})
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

func TestAuditPosture_EnabledChannelWithoutOperatorWarns(t *testing.T) {
	cfg := core.Config{}
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true}
	cfg.Security.OperatorSenderIDs = nil

	f := findCheck(AuditPosture(cfg, "", testKeystore(t)), "Operator identity")
	if f.Level != LevelWarn || !strings.Contains(f.Detail, "telegram") {
		t.Fatalf("expected LevelWarn naming telegram, got %+v", f)
	}

	cfg.Security.OperatorSenderIDs = []string{"telegram:1000000001"}
	f = findCheck(AuditPosture(cfg, "", testKeystore(t)), "Operator identity")
	if f.Level != LevelOK {
		t.Fatalf("expected LevelOK once operator_sender_ids is set, got %+v", f)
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

// TestAuditPosture_BindAddressClassification pins the bind finding against the two defects the
// old hand-rolled switch had. "::" (IPv6 all-interfaces) fell into the "specific IP" branch and was
// reported OK, so an exposed daemon passed the audit. Any hostname that was not an IP literal fell
// into the default branch and was labelled "(loopback)", so "roboticus.example.com" read as safe.
// The exposure warning reads the same all-interfaces decision, so it is pinned here too.
func TestAuditPosture_BindAddressClassification(t *testing.T) {
	cases := []struct {
		bind         string
		wantLevel    Level
		wantLoopback bool // detail carries the "(loopback)" label
		wantExposure bool // "Network exposure" warns (no API key is configured)
	}{
		{bind: "0.0.0.0", wantLevel: LevelWarn, wantExposure: true},
		{bind: "::", wantLevel: LevelWarn, wantExposure: true},
		{bind: "", wantLevel: LevelOK, wantLoopback: true}, // default is localhost
		{bind: "localhost", wantLevel: LevelOK, wantLoopback: true},
		{bind: "127.0.0.1", wantLevel: LevelOK, wantLoopback: true},
		{bind: "::1", wantLevel: LevelOK, wantLoopback: true},
		{bind: "192.168.1.10", wantLevel: LevelOK},
		{bind: "roboticus.example.com", wantLevel: LevelOK},
	}
	for _, tc := range cases {
		t.Run(tc.bind, func(t *testing.T) {
			var cfg core.Config
			cfg.Server.Bind = tc.bind
			cfg.Wallet.Path = filepath.Join(t.TempDir(), "no-wallet.json")
			got := AuditPosture(cfg, "", testKeystore(t))

			bind, ok := findingFor(got, "Bind address")
			if !ok {
				t.Fatalf("no Bind address finding in %+v", got)
			}
			if bind.Level != tc.wantLevel {
				t.Errorf("level = %q, want %q (detail %q)", bind.Level, tc.wantLevel, bind.Detail)
			}
			if gotLoopback := strings.Contains(bind.Detail, "(loopback)"); gotLoopback != tc.wantLoopback {
				t.Errorf("loopback label = %v, want %v (detail %q)", gotLoopback, tc.wantLoopback, bind.Detail)
			}
			if gotExposure := hasWarn(got, "Network exposure"); gotExposure != tc.wantExposure {
				t.Errorf("network exposure warning = %v, want %v", gotExposure, tc.wantExposure)
			}
		})
	}
}

func findingFor(findings []Finding, check string) (Finding, bool) {
	for _, f := range findings {
		if f.Check == check {
			return f, true
		}
	}
	return Finding{}, false
}
