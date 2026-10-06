package securityaudit

import (
	"strings"
	"testing"

	"kopos/internal/core"
)

// The posture report is the product's answer to "am I protected?". It reported
// LevelOK "DKIM verification: enabled" whenever the operator set the config flag,
// while internal/channel/dkim.go's verifier had ZERO production callers -- nothing
// in the process verified a signature. An operator who turned DKIM on was told a
// protection was active that did not exist, on the channel that carries inbound
// instructions.
//
// Reporting a protection that is not wired is worse than reporting none: it
// converts an unknown risk into a believed-safe one. Until dkim.go has a
// production caller, posture must say so.
func TestPostureNeverReportsDKIMAsAnActiveProtection(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.DKIM.Enabled = true
	cfg.DKIM.RequireValid = true

	for _, f := range AuditPosture(cfg, "") {
		if !strings.Contains(strings.ToLower(f.Check), "dkim") {
			continue
		}
		if f.Level == LevelOK {
			t.Fatalf("posture reports DKIM finding %q as OK (%q); the verifier has no production caller, so nothing is verified", f.Check, f.Detail)
		}
		if strings.Contains(strings.ToLower(f.Detail), "enabled") {
			t.Fatalf("posture reports DKIM as %q; that asserts a control that is not wired", f.Detail)
		}
	}
}

// And it must say so loudly enough to be an issue, not a quiet info row that an
// operator scanning for warnings will skip.
func TestPostureRaisesDKIMAsAnIssueWhenTheOperatorEnabledIt(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.DKIM.Enabled = true

	var found bool
	for _, f := range AuditPosture(cfg, "") {
		if strings.Contains(strings.ToLower(f.Check), "dkim") && f.IsIssue() {
			found = true
		}
	}
	if !found {
		t.Fatal("an operator who enabled DKIM gets no warning that verification is not implemented")
	}
}
