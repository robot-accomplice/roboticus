// security_domain.go — Mechanic SECURITY domain (v1.3.0).
//
// securityDomain is the TierProposeOnly posture-audit-and-repair domain. Like the
// config domain it is REPORT-AND-PROPOSE until the operator confirms, then it
// REPAIRS ON APPROVAL: confirming a repairable finding actually applies it
// (operator decision 2026-06-18). It is sensitive — it rewrites the operator's
// persisted security config — so it NEVER auto-applies on the heartbeat.
//
// A security repair may ONLY NORMALIZE, TIGHTEN, or ENABLE posture, never loosen
// it. The domain classifies every finding as:
//   - REPAIRABLE (safe normalize/tighten/enable, applied on confirm by the core
//     security-repairer via a backup-first reversible rewrite): blank/empty entries
//     in the protected/allowed path lists (remove = normalize); a fail-open sandbox
//     -> deny_on_empty=true (tighten); a DISABLED sandbox -> enable; DISABLED rate
//     limiting -> enable (seeding a real limit so it enforces); DKIM enabled but not
//     requiring valid signatures -> require valid. Broad config-file permissions ->
//     chmod owner-only (a filesystem-mode fix performed in this domain, outside the
//     TOML rewriter). Enabling/tightening a disabled protection only ever raises
//     posture, so the mechanic now ACTS ON these (behind confirm) rather than
//     punting them (charter: conclude -> recommend -> ACT).
//   - MANUAL (the mechanic genuinely cannot perform it — it would need a secret the
//     user must supply or a deployment-topology decision only the operator can
//     make): keystore that cannot be opened; non-absolute / overbroad "/" path
//     entries; a missing provider API key; an exposed bind address; a plaintext
//     wallet. These stay in Proposed, each carrying the EXACT remediation
//     command/steps (never a bare "needs your action").
//
// REUSE (no new posture/crypto/write logic invented here):
//   - Keystore: keystore.OpenKeystoreMachineForConfig(cfg) must succeed.
//   - Safe repairs: core.ProposedSecurityRepairs / core.ApplySecurityRepairs —
//     the same backup-then-write path the config domain uses.

package mechanic

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/securityaudit"
)

// configFileMode is the owner-only permission the mechanic restricts a
// group/other-accessible config file to (the "Config file permissions" posture
// repair). Centralized so detection, the apply, and the reversal note agree.
const configFileMode = 0o600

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
// marks whether confirming the pass will apply it (safe normalize/tighten/enable)
// or whether it needs manual operator action. For a manual finding, Remediation
// carries the EXACT operator command/steps so it never dead-ends on "needs your
// action" (charter: conclude -> recommend -> ACT; when the mechanic cannot ACT,
// it hands over the precise next step).
type SecurityFinding struct {
	Check       string `json:"check"`
	Detail      string `json:"detail"`
	Repairable  bool   `json:"repairable"`
	Remediation string `json:"remediation,omitempty"`
}

// repairFieldToPostureCheck maps a repairable core security-repair Field to the
// securityaudit.AuditPosture Check name it resolves. When the mechanic proposes an
// enable repair (sandbox/rate-limit/DKIM), the matching posture WARNING is dropped
// from the manual set so the same issue is not reported twice — once as an
// apply-on-confirm repair and once as a manual "needs your action". Keyed on the
// ACTUAL proposed repair (not a static list) so a raw-vs-loaded config divergence
// never silently drops a finding. Values mirror the Check literals in
// securityaudit.AuditPosture; TestSecurityDomain_ResidualManualCarriesRemediation
// and TestSecurityDomain_SurfacesAndActsOnPostureWarnings guard them against drift.
var repairFieldToPostureCheck = map[string]string{
	"sandbox.enabled":         "Sandbox",
	"rate_limit.enabled":      "Rate limiting",
	"config_file_permissions": "Config file permissions",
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

	repairable, err := d.repairableFindings()
	if err != nil {
		report.Err = err
		return report, err
	}
	manual := d.manualFindings(repairable)

	if !apply {
		// Propose mode: every finding (repairable + manual) is surfaced as Proposed,
		// each marked which it is. Nothing is written.
		findings := append(append([]SecurityFinding{}, repairable...), manual...)
		report.Detail = SecurityPostureReport{Findings: findings}
		report.Proposed = securityProposals(findings)
		return report, nil
	}

	// Apply mode (confirmed): apply the safe TOML repairs via the backup-first core
	// writer, then the config-file-permission chmod (a filesystem-mode fix outside
	// the TOML rewriter). Capture the pre-apply perm first so the reversal note is
	// accurate even after the rewrite recreates the file. MANUAL findings are NOT
	// applied — they stay in Proposed.
	permBroad, oldPerm := d.configPermState()
	applied, backupPath, applyErr := core.ApplySecurityRepairs(d.path, true)
	if applyErr != nil {
		report.Err = applyErr
		return report, applyErr
	}
	// Record the durably-applied TOML repairs immediately, BEFORE the independent
	// config-file chmod. The chmod can fail on its own (ownership, read-only FS); if
	// it does, the rewrites that already succeeded on disk must still surface in the
	// report rather than being dropped along with the error.
	actions := securityAppliedActions(applied, backupPath)
	report.Detail = SecurityPostureReport{Findings: manual, Applied: applied, BackupPath: backupPath}
	report.Proposed = securityProposals(manual)
	if permBroad {
		if err := os.Chmod(d.path, configFileMode); err != nil {
			// Per-item resilience: the chmod is one item. Its failure is recorded as a
			// Failed action (fail-loud via report.Err) WITHOUT discarding the TOML
			// repairs above, which are already applied on disk.
			report.Applied = actions
			report.Failed = append(report.Failed, Action{
				Summary: fmt.Sprintf("config_file_permissions: restrict %s to %#o", d.path, configFileMode),
				Error:   err.Error(),
			})
			report.Err = err
			return report, err
		}
		actions = append(actions, Action{
			Summary:  fmt.Sprintf("config_file_permissions: restricted %s to %#o (was %#o)", d.path, configFileMode, oldPerm),
			Reversal: fmt.Sprintf("chmod %#o %s", oldPerm, d.path),
		})
	}
	report.Applied = actions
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
	out := make([]SecurityFinding, 0, len(repairs)+1)
	for _, r := range repairs {
		out = append(out, SecurityFinding{
			Check:      r.Field,
			Detail:     fmt.Sprintf("%s (%s)", r.Detail, r.Kind),
			Repairable: true,
		})
	}
	// Config-file permissions are a filesystem-mode fix the mechanic PERFORMS on
	// confirm (chmod to owner-only) rather than a manual step — nothing the mechanic
	// can do itself should require operator action.
	out = append(out, d.configPermFinding()...)
	return out, nil
}

// configPermState reports whether the persisted config file is group/other-
// accessible (broad) and its current permission bits. It mirrors the AuditPosture
// "Config file permissions" check and is POSIX-only for the same reason: Go
// synthesizes mode bits on Windows (access is ACL-governed there), so a mode-based
// check would false-positive on every Windows install.
func (d securityDomain) configPermState() (broad bool, perm os.FileMode) {
	if runtime.GOOS == "windows" {
		return false, 0
	}
	p := strings.TrimSpace(d.path)
	if p == "" {
		return false, 0
	}
	info, err := os.Stat(p)
	if err != nil {
		return false, 0
	}
	perm = info.Mode().Perm()
	return perm&0o077 != 0, perm
}

// configPermFinding returns the repairable config-file-permission finding when the
// persisted config is group/other-accessible. Its Check name is mapped in
// repairFieldToPostureCheck so the duplicate AuditPosture warning is deduped away.
func (d securityDomain) configPermFinding() []SecurityFinding {
	broad, perm := d.configPermState()
	if !broad {
		return nil
	}
	return []SecurityFinding{{
		Check:      "config_file_permissions",
		Detail:     fmt.Sprintf("config file is group/other-accessible (%#o); restrict to %#o", perm, configFileMode),
		Repairable: true,
	}}
}

// manualFindings returns the diagnostic / operator-judgment findings from the
// LOADED runtime config: keystore health, non-absolute path entries, the overbroad
// "/" allowlist, and the posture WARNINGS the mechanic cannot safely auto-apply
// (a secret it must not fabricate, or a deployment-topology decision). These are
// never auto-applied; each carries exact remediation steps. repairable is the set
// of repairs already proposed, used to drop posture warnings now handled as
// apply-on-confirm enables so no finding is reported twice.
func (d securityDomain) manualFindings(repairable []SecurityFinding) []SecurityFinding {
	var findings []SecurityFinding
	findings = append(findings, d.checkKeystore()...)
	findings = append(findings, manualPathFindings("allowed_path", d.cfg.Security.Filesystem.ScriptAllowedPaths)...)
	findings = append(findings, manualPathFindings("allowed_path", d.cfg.Security.Filesystem.ToolAllowedPaths)...)
	findings = append(findings, d.postureFindings(coveredPostureChecks(repairable))...)
	return findings
}

// coveredPostureChecks derives which AuditPosture checks are already covered by a
// proposed repairable enable, so postureFindings can drop the duplicate warning.
func coveredPostureChecks(repairable []SecurityFinding) map[string]struct{} {
	covered := make(map[string]struct{})
	for _, r := range repairable {
		if check, ok := repairFieldToPostureCheck[r.Check]; ok {
			covered[check] = struct{}{}
		}
	}
	return covered
}

// postureFindings surfaces the shared authoritative posture WARNINGS (bind/network
// exposure, config-file permissions, wallet encryption, missing provider keys) as
// MANUAL findings with exact remediation steps, so `mechanic security` agrees with
// `roboticus security audit` instead of printing "healthy" while posture is degraded
// (#18). It calls the SAME securityaudit.AuditPosture both surfaces share. Checks the
// mechanic now ACTS ON as apply-on-confirm enables (sandbox, rate-limiting, DKIM
// require-valid) are dropped here via covered — they are surfaced as repairable
// findings instead, so the same issue is never reported twice. The residual set is
// exactly what the mechanic genuinely cannot perform: it would need a secret it must
// not fabricate (a provider key, wallet material) or a deployment-topology decision
// only the operator can make (loopback vs. exposed bind).
func (d securityDomain) postureFindings(covered map[string]struct{}) []SecurityFinding {
	var out []SecurityFinding
	// A keystore that cannot open is reported by checkKeystore; here a nil keystore only
	// makes the provider-key check report the keys as unverified.
	ks, _ := keystore.OpenKeystoreMachineForConfig(d.cfg)
	for _, f := range securityaudit.AuditPosture(*d.cfg, d.path, ks) {
		if !f.IsIssue() {
			continue
		}
		if _, ok := covered[f.Check]; ok {
			continue // handled as a repairable enable, not a manual finding
		}
		out = append(out, SecurityFinding{
			Check:       f.Check,
			Detail:      f.Detail,
			Repairable:  false,
			Remediation: postureRemediation(f.Check),
		})
	}
	return out
}

// postureRemediation returns the EXACT operator command/steps for a posture warning
// the mechanic genuinely cannot perform itself (it needs a secret the user must
// supply, or a deployment-topology decision). Commands are real CLI surfaces
// (`roboticus config set`, `roboticus keystore set`, `roboticus setup`) so the
// operator can act with a copy-paste, never a bare "needs your action".
func postureRemediation(check string) string {
	switch check {
	case "Provider API keys":
		return "add a provider key: `roboticus setup` (guided), or `roboticus keystore set <name>_api_key` (type the key at the prompt) then set [providers.<name>].api_key_ref"
	case "Bind address", "Network exposure":
		return "bind to loopback: `roboticus config set server.bind localhost`; or, if remote exposure is intended, add an API key: `roboticus keystore set <name>_api_key` (type the key at the prompt)"
	case "Approval workflow":
		return "turn on operator approval for gated tools: `roboticus config set approvals.enabled true`; until then a gated tool runs with only a logged warning"
	case "Wallet file":
		return "secure the wallet key material yourself (encrypt at rest / `chmod 600` the file); the mechanic never reads or rewrites wallet keys"
	case "Operator identity":
		return "claim your channel identity as operator: `roboticus operator claim` (or set security.operator_sender_ids in roboticus.toml)"
	case "Inbound sender authentication":
		// The mechanic must NOT auto-enable this. The check needs TWO settings, and one
		// of them (channels.email.authserv_id) is the identity of the operator's own mail
		// provider. The mechanic cannot know that value, and a wrong value authenticates
		// nobody while reading as configured. It previously OFFERED dkim.require_valid as
		// an apply-on-confirm enable, which told the operator the hole was closed.
		return "inbound sender authentication needs BOTH settings; either one alone authenticates nobody. Set the authserv-id of your own mail provider, exactly as it appears in the Authentication-Results header of mail you receive: `roboticus config set channels.email.authserv_id <PROVIDER-ID>`. Turn on local signature verification: `roboticus config set dkim.enabled true`. Until both are set, inbound email stays capped at Peer authority. Restrict who may mail the agent in any case: set channels.email.allowed_senders (an empty list refuses all inbound mail)"
	default:
		return ""
	}
}

// checkKeystore reports if the keystore home cannot be opened for the configured
// instance. It reuses the runtime keystore opener (no new crypto here). This is
// always MANUAL — a broken keystore needs operator action, not an auto-rewrite.
func (d securityDomain) checkKeystore() []SecurityFinding {
	if _, err := keystore.OpenKeystoreMachineForConfig(d.cfg); err != nil {
		return []SecurityFinding{{
			Check:       "keystore_health",
			Detail:      "keystore cannot be opened for this instance: " + err.Error(),
			Remediation: "resolve the keystore for this instance (see the error above); the mechanic never rewrites keystore/key material. Re-run `roboticus security audit` after fixing.",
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
				Check:       kind,
				Detail:      fmt.Sprintf("%s %q is not an absolute path", kind, p),
				Remediation: fmt.Sprintf("replace %q with an absolute path in the config's security.%ss list; a relative path cannot be safely resolved.", p, kind),
			})
			continue
		}
		if c := filepath.Clean(p); c == string(filepath.Separator) || c == "/" {
			findings = append(findings, SecurityFinding{
				Check:       kind,
				Detail:      fmt.Sprintf("%s %q is overbroad (covers the entire filesystem)", kind, p),
				Remediation: fmt.Sprintf("narrow the %s to the specific directories it needs (remove the \"/\" entry); scoping the filesystem is your call, so the mechanic will not auto-narrow it.", kind),
			})
		}
	}
	return findings
}

// securityRepairsKey is the SINGLE Selection key shared by every REPAIRABLE
// security finding. The safe-repair writer (core.ApplySecurityRepairs) rewrites
// the healable posture fields atomically, so the repairable findings are accepted
// or declined as a whole. Manual findings get no key: they carry their exact
// operator steps in Remediation and are never auto-applied.
// NOTE (integration/Audit): per-finding individual acceptance (accept sandbox,
// decline rate-limiting) is the more act-not-punt UX but needs the atomic
// ApplySecurityRepairs writer to apply a subset; kept as the shared-key model here
// and flagged for a follow-up that wires manual-action's individual primitives.
const securityRepairsKey = "security:repairs"

// securityProposals renders findings as Proposed actions. A repairable finding is
// applied on confirm (shared key — core.ApplySecurityRepairs heals the posture
// fields atomically, accepted or declined as a whole). A manual finding the
// mechanic will not perform itself carries its exact operator steps in Remediation,
// so it never dead-ends on a bare "needs your action".
func securityProposals(findings []SecurityFinding) []Action {
	out := make([]Action, 0, len(findings))
	for _, f := range findings {
		a := Action{Summary: fmt.Sprintf("%s: %s", f.Check, f.Detail)}
		if f.Repairable {
			a.Key = securityRepairsKey
			a.Reversal = "applied on confirmation (decline to leave the config unchanged)"
		} else {
			a.Reversal = "the mechanic does not change this automatically"
			a.Remediation = f.Remediation
		}
		out = append(out, a)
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
