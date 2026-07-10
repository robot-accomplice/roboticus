// security_domain.go — Mechanic SECURITY domain (v1.3.0).
//
// securityDomain is the TierProposeOnly posture-audit-and-repair domain. Like the
// config domain it is REPORT-AND-PROPOSE until the operator confirms, then it
// REPAIRS ON APPROVAL: confirming a repairable finding actually applies it
// (operator decision 2026-06-18). It is sensitive — it rewrites the operator's
// persisted security config — so it NEVER auto-applies on the heartbeat.
//
// A security repair may ONLY NORMALIZE or TIGHTEN posture, never loosen it. The
// domain classifies every finding as:
//   - REPAIRABLE (safe normalize/tighten): blank/empty entries in the protected/
//     allowed path lists (remove = normalize); a fail-open sandbox (enabled,
//     empty allowlist, deny_on_empty_allowlist=false) -> set deny_on_empty=true
//     (fail closed = tighten). These are detected and applied by the core
//     security-repairer (backup-first reversible rewrite) and only on confirm.
//   - MANUAL (needs operator judgment, NEVER auto-applied): keystore that cannot
//     be opened; non-absolute path entries (can't be safely resolved); the
//     overbroad root ("/") allowlist (narrowing is the operator's call). These
//     stay in Proposed marked "manual — needs your action" in both modes.
//
// REUSE (no new posture/crypto/write logic invented here):
//   - Keystore: core.OpenKeystoreMachineForConfig(cfg) must succeed.
//   - Safe repairs: core.ProposedSecurityRepairs / core.ApplySecurityRepairs —
//     the same backup-then-write path the config domain uses.

package mechanic

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/securityaudit"
)

// securityDomain audits security posture and, on confirmation, applies the safe
// (normalize/tighten) repairs. cfg is the loaded runtime config (manual posture
// checks + keystore); path is the persisted config path (the backup-first
// rewrite target). Without a path the domain can still REPORT but cannot apply.
type securityDomain struct {
	cfg  *core.Config
	path string
}

func (d securityDomain) Name() string   { return DomainSecurity }
func (d securityDomain) Tier() RiskTier { return TierProposeOnly }

// SecurityFinding is one posture issue surfaced for operator review. Repairable
// marks whether confirming the pass will apply it (safe normalize/tighten) or
// whether it needs manual operator action.
type SecurityFinding struct {
	Check      string `json:"check"`
	Detail     string `json:"detail"`
	Repairable bool   `json:"repairable"`
}

// SecurityPostureReport is the typed Detail of a security pass. Findings carries
// every finding (repairable + manual, each flagged); when an apply confirmed the
// safe repairs, Applied lists the changes written and BackupPath is the .bak.
type SecurityPostureReport struct {
	Findings   []SecurityFinding     `json:"findings,omitempty"`
	Applied    []core.SecurityRepair `json:"applied,omitempty"`
	BackupPath string                `json:"backup_path,omitempty"`
}

// Repair classifies posture findings and, when apply is true (reached ONLY after
// the runner verified operator confirmation), applies the REPAIRABLE ones via the
// backup-first core writer. MANUAL findings are never applied: they stay in
// Proposed in both modes. apply=false (the heartbeat) writes NOTHING.
func (d securityDomain) Repair(_ context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	if d.cfg == nil {
		return report, nil
	}

	manual := d.manualFindings()
	repairable, err := d.repairableFindings()
	if err != nil {
		report.Err = err
		return report, err
	}

	if !apply {
		// Propose mode: every finding (repairable + manual) is surfaced as Proposed,
		// each marked which it is. Nothing is written.
		findings := append(append([]SecurityFinding{}, repairable...), manual...)
		report.Detail = SecurityPostureReport{Findings: findings}
		report.Proposed = securityProposals(findings)
		return report, nil
	}

	// Apply mode (confirmed): apply the safe repairs via the backup-first core
	// writer. MANUAL findings are NOT applied — they stay in Proposed.
	applied, backupPath, applyErr := core.ApplySecurityRepairs(d.path, true)
	if applyErr != nil {
		report.Err = applyErr
		return report, applyErr
	}
	report.Detail = SecurityPostureReport{Findings: manual, Applied: applied, BackupPath: backupPath}
	report.Applied = securityAppliedActions(applied, backupPath)
	report.Proposed = securityProposals(manual)
	return report, nil
}

// repairableFindings returns the SAFE (normalize/tighten) findings detected from
// the persisted config, projected to SecurityFinding with Repairable=true. When
// there is no path (report-only deps) it returns none — there is nothing to
// rewrite, so nothing is offered as repairable.
func (d securityDomain) repairableFindings() ([]SecurityFinding, error) {
	if strings.TrimSpace(d.path) == "" {
		return nil, nil
	}
	repairs, err := core.ProposedSecurityRepairs(d.path)
	if err != nil {
		return nil, err
	}
	out := make([]SecurityFinding, 0, len(repairs))
	for _, r := range repairs {
		out = append(out, SecurityFinding{
			Check:      r.Field,
			Detail:     fmt.Sprintf("%s (%s)", r.Detail, r.Kind),
			Repairable: true,
		})
	}
	return out, nil
}

// manualFindings returns the diagnostic / operator-judgment findings from the
// LOADED runtime config: keystore health, non-absolute path entries, and the
// overbroad "/" allowlist. These are never auto-applied.
func (d securityDomain) manualFindings() []SecurityFinding {
	var findings []SecurityFinding
	findings = append(findings, d.checkKeystore()...)
	findings = append(findings, manualPathFindings("protected_path", d.cfg.Security.ProtectedPaths)...)
	findings = append(findings, manualPathFindings("allowed_path", d.cfg.Security.Filesystem.ScriptAllowedPaths)...)
	findings = append(findings, manualPathFindings("allowed_path", d.cfg.Security.Filesystem.ToolAllowedPaths)...)
	findings = append(findings, d.postureFindings()...)
	return findings
}

// postureFindings surfaces the shared authoritative posture WARNINGS (sandbox,
// rate-limiting, bind/network exposure, config-file permissions, wallet encryption,
// DKIM) as MANUAL findings, so `mechanic security` agrees with `roboticus security
// audit` instead of printing "healthy" while posture is degraded (#18). It calls the
// SAME securityaudit.AuditPosture both surfaces share — no separate, lenient check.
// These are advisory: enabling sandbox or rate-limiting is the operator's call, so
// the mechanic surfaces them as manual and never auto-applies them.
func (d securityDomain) postureFindings() []SecurityFinding {
	var out []SecurityFinding
	for _, f := range securityaudit.AuditPosture(*d.cfg, d.path) {
		if !f.IsIssue() {
			continue
		}
		out = append(out, SecurityFinding{Check: f.Check, Detail: f.Detail, Repairable: false})
	}
	return out
}

// checkKeystore reports if the keystore home cannot be opened for the configured
// instance. It reuses the runtime keystore opener (no new crypto here). This is
// always MANUAL — a broken keystore needs operator action, not an auto-rewrite.
func (d securityDomain) checkKeystore() []SecurityFinding {
	if _, err := core.OpenKeystoreMachineForConfig(d.cfg); err != nil {
		return []SecurityFinding{{
			Check:  "keystore_health",
			Detail: "keystore cannot be opened for this instance: " + err.Error(),
		}}
	}
	return nil
}

// isAbsConfigPath reports whether a configured filesystem path is absolute,
// treating a unix-style leading "/" as absolute on every OS. Config paths are
// portable values (a deployment may carry unix-style paths), so the manual-drift
// check must not call a "/etc/..." path non-absolute on Windows (where
// filepath.IsAbs requires a drive letter).
func isAbsConfigPath(p string) bool {
	return filepath.IsAbs(p) || strings.HasPrefix(p, "/")
}

// manualPathFindings flags the MANUAL drift in a configured path list: a
// non-absolute path (can't be safely resolved) and the overbroad root ("/")
// which would protect/allow the whole filesystem (narrowing is the operator's
// call). Blank entries are NOT reported here — they are a safe repairable
// normalize handled by the core repairer.
func manualPathFindings(kind string, paths []string) []SecurityFinding {
	var findings []SecurityFinding
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if !isAbsConfigPath(p) {
			findings = append(findings, SecurityFinding{
				Check:  kind,
				Detail: fmt.Sprintf("%s %q is not an absolute path", kind, p),
			})
			continue
		}
		if c := filepath.Clean(p); c == string(filepath.Separator) || c == "/" {
			findings = append(findings, SecurityFinding{
				Check:  kind,
				Detail: fmt.Sprintf("%s %q is overbroad (covers the entire filesystem)", kind, p),
			})
		}
	}
	return findings
}

// securityRepairsKey is the SINGLE Selection key shared by every REPAIRABLE
// security finding. The safe-repair writer (core.ApplySecurityRepairs) rewrites
// the healable posture fields atomically, so the repairable findings are accepted
// or declined as a whole. Manual findings get no key: they are informational and
// never auto-applied.
const securityRepairsKey = "security:repairs"

// securityProposals renders findings as Proposed actions. The Reversal makes the
// contract explicit per finding: a repairable one is applied on confirm (decline
// to leave it); a manual one is never auto-applied and needs operator action.
// Repairable findings share securityRepairsKey (one all-or-nothing confirm);
// manual findings are keyless (shown, never prompted, never applied).
func securityProposals(findings []SecurityFinding) []Action {
	out := make([]Action, 0, len(findings))
	for _, f := range findings {
		reversal := "manual: needs your action; the mechanic never auto-applies this finding"
		key := ""
		if f.Repairable {
			reversal = "applied on confirmation (decline to leave the config unchanged)"
			key = securityRepairsKey
		}
		out = append(out, Action{
			Key:      key,
			Summary:  fmt.Sprintf("%s: %s", f.Check, f.Detail),
			Reversal: reversal,
		})
	}
	return out
}

// securityAppliedActions renders the applied safe repairs as Applied actions,
// carrying the backup path as the reversal (restore the .bak), mirroring the
// config domain's apply output.
func securityAppliedActions(applied []core.SecurityRepair, backupPath string) []Action {
	bak := strings.TrimSpace(backupPath)
	reversal := "restore the previous config from backups/"
	if bak != "" {
		reversal = "restore the backed-up config: " + bak
	}
	out := make([]Action, 0, len(applied))
	for _, r := range applied {
		out = append(out, Action{
			Summary:  fmt.Sprintf("%s: %s (%s)", r.Field, r.Detail, r.Kind),
			Reversal: reversal,
		})
	}
	return out
}
