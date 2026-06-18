// security_domain.go — Mechanic SECURITY domain (v1.3.0).
//
// securityDomain is the TierProposeOnly posture-audit domain. It is unique among
// the mechanic domains: it is REPORT-AND-PROPOSE ONLY and NEVER mutates, even
// when apply=true (confirmed). Security repairs are an operator decision, not an
// autonomous one — the domain only surfaces findings; the operator acts by hand.
// The "never mutates" invariant is asserted in code (Repair ignores apply for
// any write) and proven by a test (apply=true applies NOTHING).
//
// REUSE (no new posture logic invented here):
//   - Keystore: core.OpenKeystoreMachineForConfig(cfg) must succeed (the keystore
//     home is openable). Reported if it cannot be opened.
//   - Protected/allowed paths: core.SecurityConfig.ProtectedPaths /
//     Filesystem.AllowedPaths are checked for drift — empty/blank entries,
//     non-absolute paths, and the overbroad root ("/") which would protect (or
//     allow) the entire filesystem.
//   - Authority/sandbox sanity: reports remaining allowlist-authority
//     inconsistencies (the unwired-authority + ceiling coherence are fixed
//     elsewhere; this only REPORTS what is still detectable) and a sandbox that
//     is enabled with an empty allowlist.

package mechanic

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"roboticus/internal/core"
)

// securityDomain audits security posture from cfg. It never holds a store: it
// performs no writes by construction.
type securityDomain struct {
	cfg *core.Config
}

func (d securityDomain) Name() string   { return DomainSecurity }
func (d securityDomain) Tier() RiskTier { return TierProposeOnly }

// SecurityFinding is one posture issue surfaced for operator review.
type SecurityFinding struct {
	Check  string `json:"check"`
	Detail string `json:"detail"`
}

// SecurityPostureReport is the typed Detail of a security pass: every posture
// finding. There is never an "applied" list — the domain does not mutate.
type SecurityPostureReport struct {
	Findings []SecurityFinding `json:"findings,omitempty"`
}

// Repair audits posture and returns findings as Proposed. apply is DELIBERATELY
// IGNORED for any mutation: a security domain never writes, even confirmed. The
// findings stay Proposed (needs approval) in both modes — the only difference an
// apply could make elsewhere (an actual write) is forbidden here by design.
func (d securityDomain) Repair(_ context.Context, _ bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	if d.cfg == nil {
		return report, nil
	}

	findings := d.audit()
	report.Detail = SecurityPostureReport{Findings: findings}
	report.Proposed = securityActions(findings)
	// Applied is left nil unconditionally: REPORT-AND-PROPOSE ONLY. This is the
	// in-code assertion of the never-mutates invariant — there is no apply branch.
	return report, nil
}

// audit runs the posture checks and returns findings.
func (d securityDomain) audit() []SecurityFinding {
	var findings []SecurityFinding
	findings = append(findings, d.checkKeystore()...)
	findings = append(findings, checkPathList("protected_path", d.cfg.Security.ProtectedPaths)...)
	findings = append(findings, checkPathList("allowed_path", d.cfg.Security.Filesystem.ScriptAllowedPaths)...)
	findings = append(findings, checkPathList("allowed_path", d.cfg.Security.Filesystem.ToolAllowedPaths)...)
	findings = append(findings, d.checkSandbox()...)
	return findings
}

// checkKeystore reports if the keystore home cannot be opened for the configured
// instance. It reuses the runtime keystore opener (no new crypto here).
func (d securityDomain) checkKeystore() []SecurityFinding {
	if _, err := core.OpenKeystoreMachineForConfig(d.cfg); err != nil {
		return []SecurityFinding{{
			Check:  "keystore_health",
			Detail: "keystore cannot be opened for this instance: " + err.Error(),
		}}
	}
	return nil
}

// checkPathList flags drift in a configured path list: blank entries,
// non-absolute paths, and the overbroad root ("/") which would protect/allow the
// whole filesystem.
func checkPathList(kind string, paths []string) []SecurityFinding {
	var findings []SecurityFinding
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			findings = append(findings, SecurityFinding{
				Check:  kind,
				Detail: "blank " + kind + " entry in configuration",
			})
			continue
		}
		if !filepath.IsAbs(p) {
			findings = append(findings, SecurityFinding{
				Check:  kind,
				Detail: fmt.Sprintf("%s %q is not an absolute path", kind, p),
			})
			continue
		}
		if filepath.Clean(p) == string(filepath.Separator) {
			findings = append(findings, SecurityFinding{
				Check:  kind,
				Detail: fmt.Sprintf("%s %q is overbroad (covers the entire filesystem)", kind, p),
			})
		}
	}
	return findings
}

// checkSandbox flags a sandbox that is enabled but has no allowlist, which is an
// inconsistent posture (confinement on, but nothing reachable).
func (d securityDomain) checkSandbox() []SecurityFinding {
	sb := d.cfg.Security.Filesystem
	if d.cfg.Sandbox.Enabled && len(d.cfg.Sandbox.AllowedPaths) == 0 && !sb.DenyOnEmptyAllowlist {
		return []SecurityFinding{{
			Check:  "sandbox_sanity",
			Detail: "sandbox is enabled with an empty allowlist and deny_on_empty_allowlist=false (permissive)",
		}}
	}
	return nil
}

// securityActions renders findings as Proposed actions. Every reversal makes the
// report-only contract explicit: there is nothing to undo because nothing is
// written; the operator must act by hand.
func securityActions(findings []SecurityFinding) []Action {
	out := make([]Action, 0, len(findings))
	for _, f := range findings {
		out = append(out, Action{
			Summary:  fmt.Sprintf("%s: %s", f.Check, f.Detail),
			Reversal: "report-only; the mechanic never changes security config — needs approval and manual action",
		})
	}
	return out
}
