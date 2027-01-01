package securityaudit

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The posture report is the product's answer to "am I protected?". It once reported
// LevelOK "DKIM verification: enabled" whenever the operator set the config flag,
// while internal/channel/dkim.go's verifier had ZERO production callers -- nothing in
// the process verified a signature. An operator who turned DKIM on was told a
// protection was active that did not exist, on the channel that carries inbound
// instructions. Reporting a protection that is not wired is worse than reporting
// none: it converts an unknown risk into a believed-safe one.
//
// The control now exists (KOP-324) and takes TWO settings: channels.email.authserv_id
// selects the provider whose Authentication-Results header is trusted, and dkim.enabled
// runs the local signature check. A sender passes only when BOTH pass, so either
// setting alone authenticates nobody. These tests pin the same rule the old ones did,
// against the real implementation: posture may say OK only when the control actually
// authenticates somebody.

const senderAuthCheck = "inbound sender authentication"

func senderAuthFinding(t *testing.T, cfg core.Config) Finding {
	t.Helper()
	for _, f := range AuditPosture(cfg, "", nil) {
		if strings.Contains(strings.ToLower(f.Check), senderAuthCheck) {
			return f
		}
	}
	t.Fatalf("posture reports nothing about inbound sender authentication")
	return Finding{}
}

// A half-configured control authenticates NOBODY. Each half must read as an issue,
// loudly enough that an operator scanning for warnings sees it, and must never read
// as OK.
func TestPostureRaisesHalfConfiguredSenderAuthAsAnIssue(t *testing.T) {
	tests := []struct {
		name       string
		dkim       bool
		authservID string
	}{
		{name: "local DKIM on, no provider id", dkim: true},
		{name: "provider id set, local DKIM off", authservID: "mx.provider.example"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := core.DefaultConfig()
			cfg.DKIM.Enabled = tt.dkim
			cfg.DKIM.RequireValid = true // inert: it must not buy an OK either
			cfg.Channels.Email = &core.EmailConfig{AuthservID: tt.authservID}

			f := senderAuthFinding(t, cfg)
			if !f.IsIssue() {
				t.Fatalf("half-configured sender authentication is reported as %q (%q); no sender is authenticated, so this must be a warning", f.Level, f.Detail)
			}
			if f.Level == LevelOK {
				t.Fatalf("posture reports %q as OK; that asserts a control that authenticates nobody", f.Detail)
			}
		})
	}
}

// Fully configured is the ONLY state that may read as OK, and the detail must name
// the provider the operator trusted, so the report can be checked against the
// headers of mail they actually receive.
func TestPostureReportsFullyWiredSenderAuthAsActive(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.DKIM.Enabled = true
	cfg.Channels.Email = &core.EmailConfig{AuthservID: "mx.provider.example"}

	f := senderAuthFinding(t, cfg)
	if f.Level != LevelOK {
		t.Fatalf("both settings are on and the verifier is wired, yet posture reports %q (%q)", f.Level, f.Detail)
	}
	if !strings.Contains(f.Detail, "mx.provider.example") {
		t.Errorf("detail must name the trusted provider so the operator can check it: %q", f.Detail)
	}
}

// Off is not an issue -- it is a deliberate posture -- but it must still tell the
// operator what it costs them, because inbound mail then carries no authenticated
// identity at all.
func TestPostureReportsSenderAuthOffWithoutClaimingProtection(t *testing.T) {
	f := senderAuthFinding(t, core.DefaultConfig())
	if f.Level != LevelInfo {
		t.Fatalf("sender authentication is off by default; posture reports %q (%q)", f.Level, f.Detail)
	}
	if !strings.Contains(strings.ToLower(f.Detail), "peer") {
		t.Errorf("detail must say inbound mail stays capped at Peer authority: %q", f.Detail)
	}
}
