package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// writeTempSecurityConfig writes raw TOML to a throwaway config file under
// t.TempDir and returns its path, so the security domain only ever reads/writes a
// disposable file — never ~/.roboticus or ~/.roboticus-dev.
func writeTempSecurityConfig(t *testing.T, toml string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

// TestSecurityDomain_ManualAnomalyNeverApplied seeds an overbroad protected path
// ("/"), which is a MANUAL finding (narrowing is the operator's call). It must be
// proposed in propose mode AND stay in Proposed under confirmed apply — a manual
// finding is never auto-applied even when the operator confirms the pass.
func TestSecurityDomain_ManualAnomalyNeverApplied(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	path := filepath.Join(home, "roboticus.toml")
	// sandbox + rate limiting already enabled so the ONLY finding is the manual
	// overbroad "/" path — this test isolates that the manual finding is never
	// auto-applied (the enable repairs are covered by their own tests).
	original := "[security.filesystem]\nscript_allowed_paths = [\"/\"]\n\n[sandbox]\nenabled = true\n\n[rate_limit]\nenabled = true\nrequests_per_window = 100\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg := &core.Config{}
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{"/"}
	cfg.Sandbox.Enabled = true
	cfg.RateLimit.Enabled = true
	cfg.Database.Path = filepath.Join(home, "state.db")

	d := securityDomain{cfg: cfg, path: path}

	prop, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if len(prop.Applied) != 0 {
		t.Fatalf("propose mode must apply nothing, got %+v", prop.Applied)
	}
	if !actionMentions(prop.Proposed, "/") {
		t.Fatalf("expected the overbroad protected path in proposal, got %+v", prop.Proposed)
	}

	// Confirmed apply: the MANUAL overbroad path is still NOT applied.
	appl, err := d.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply Repair: %v", err)
	}
	if len(appl.Applied) != 0 {
		t.Fatalf("manual overbroad-path finding MUST NOT be auto-applied; got %+v", appl.Applied)
	}
	if !actionMentions(appl.Proposed, "/") {
		t.Fatalf("manual finding must stay in Proposed under confirmed apply; got %+v", appl.Proposed)
	}
	// SAFETY: the overbroad path must remain on disk verbatim (never auto-narrowed).
	after, _ := os.ReadFile(path)
	if string(after) != original {
		t.Fatalf("confirmed apply must not touch the manual overbroad path; file now:\n%s", after)
	}
}

// TestSecurityDomain_RepairableAppliedOnConfirm seeds a blank script_allowed_paths
// entry + a fail-open sandbox (both safe REPAIRABLE) and proves: propose mode
// surfaces them as repairable with no write; confirmed apply removes the blank
// entry and fails the sandbox closed (backup written; config still valid).
func TestSecurityDomain_RepairableAppliedOnConfirm(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	path := filepath.Join(home, "roboticus.toml")
	// rate limiting already enabled to isolate the normalize + tighten behavior this
	// test targets from the separate enable repairs (sandbox is already on).
	original := "[security.filesystem]\nscript_allowed_paths = [\"/etc/secrets\", \"\"]\ndeny_on_empty_allowlist = false\n\n[sandbox]\nenabled = true\nallowed_paths = []\n\n[rate_limit]\nenabled = true\nrequests_per_window = 100\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg := &core.Config{}
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{"/etc/secrets", ""}
	cfg.Sandbox.Enabled = true
	cfg.RateLimit.Enabled = true
	cfg.Database.Path = filepath.Join(home, "state.db")

	d := securityDomain{cfg: cfg, path: path}

	// Propose: repairable findings surfaced, file untouched.
	prop, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose Repair: %v", err)
	}
	if len(prop.Applied) != 0 {
		t.Fatalf("propose mode must apply nothing, got %+v", prop.Applied)
	}
	if !actionMentions(prop.Proposed, "deny_on_empty_allowlist") {
		t.Fatalf("expected fail-closed sandbox proposal, got %+v", prop.Proposed)
	}
	if after, _ := os.ReadFile(path); string(after) != original {
		t.Fatalf("propose mode mutated the config file")
	}

	// Confirmed apply: repairable findings are written.
	appl, err := d.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply Repair: %v", err)
	}
	if len(appl.Applied) != 2 {
		t.Fatalf("expected 2 applied repairs on confirm; got %+v", appl.Applied)
	}

	reloaded, err := core.LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("reload repaired config: %v", err)
	}
	if got := reloaded.Security.Filesystem.ScriptAllowedPaths; len(got) != 1 || got[0] != "/etc/secrets" {
		t.Fatalf("blank entry not normalized on disk: %+v", got)
	}
	if !reloaded.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatalf("sandbox was not failed closed on disk (posture must tighten)")
	}
}

// TestSecurityDomain_HealthyProposesNothing proves a sane posture (resolvable
// protected path, openable keystore home, no fail-open sandbox) proposes nothing.
func TestSecurityDomain_HealthyProposesNothing(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	// A genuinely healthy posture now also requires the shared posture checks to be
	// clean (#18): sandbox + rate-limiting enabled, a provider key present, and no
	// plaintext wallet — otherwise the mechanic correctly surfaces (and offers to
	// act on) those warnings. The persisted file must match cfg, because the
	// repairable-enable detector reads the file (in prod cfg is loaded from it).
	secrets := filepath.ToSlash(filepath.Join(home, "secrets"))
	path := writeTempSecurityConfig(t, "[security.filesystem]\nscript_allowed_paths = [\""+secrets+"\"]\n\n[sandbox]\nenabled = true\n\n[rate_limit]\nenabled = true\nrequests_per_window = 100\n")

	cfg := &core.Config{}
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{filepath.Join(home, "secrets")}
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Sandbox.Enabled = true
	cfg.RateLimit.Enabled = true
	// A local provider needs no key. A key REF alone is not healthy (KOP-343): the
	// audit now checks the keystore for the secret, and this temp home holds none.
	cfg.Providers = map[string]core.ProviderConfig{"local": {IsLocal: true}}
	cfg.Approvals.Enabled = true
	cfg.Wallet.Path = filepath.Join(home, "no-wallet.json")

	d := securityDomain{cfg: cfg, path: path}
	rep, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if len(rep.Proposed) != 0 {
		t.Fatalf("healthy posture must propose nothing, got %+v", rep.Proposed)
	}
}

// TestSecurityDomain_SurfacesAndActsOnPostureWarnings pins the #18 fix AND the
// charter fix: when posture is degraded (sandbox + rate-limiting disabled — exactly
// what the authoritative `roboticus security audit` warns on), the mechanic must not
// only SURFACE those warnings (never print "healthy" while degraded) but now OFFER TO
// FIX them as apply-on-confirm enables — not punt them as "needs your action". Each
// must appear exactly ONCE (no duplicate manual + repairable for the same issue).
func TestSecurityDomain_SurfacesAndActsOnPostureWarnings(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	secrets := filepath.ToSlash(filepath.Join(home, "secrets"))
	// File and cfg both show sandbox + rate limiting disabled (in prod cfg is loaded
	// from the file). Nothing else is degraded, so these are the only findings.
	path := writeTempSecurityConfig(t, "[security.filesystem]\nscript_allowed_paths = [\""+secrets+"\"]\n\n[sandbox]\nenabled = false\n\n[rate_limit]\nenabled = false\n")

	cfg := &core.Config{}
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{filepath.Join(home, "secrets")}
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Providers = map[string]core.ProviderConfig{"deepseek": {APIKeyRef: "ref"}}
	cfg.Wallet.Path = filepath.Join(home, "no-wallet.json")
	cfg.Sandbox.Enabled = false
	cfg.RateLimit.Enabled = false

	d := securityDomain{cfg: cfg, path: path}
	rep, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}

	// Each degraded subsystem is surfaced exactly once, as a repairable enable
	// (Reversal = "applied on confirmation"), never as a dead-end manual finding.
	sandbox := actionsMatching(rep.Proposed, "sandbox.enabled")
	ratelimit := actionsMatching(rep.Proposed, "rate_limit.enabled")
	if len(sandbox) != 1 || len(ratelimit) != 1 {
		t.Fatalf("expected exactly one sandbox + one rate_limit finding (no duplicate manual+repairable), got sandbox=%d ratelimit=%d in %+v", len(sandbox), len(ratelimit), rep.Proposed)
	}
	for _, a := range append(sandbox, ratelimit...) {
		if !strings.Contains(a.Reversal, "applied on confirmation") {
			t.Fatalf("posture warning must be an apply-on-confirm enable, not a manual punt: %+v", a)
		}
	}
}

// TestSecurityDomain_ResidualManualCarriesRemediation proves the charter contract
// for findings the mechanic genuinely cannot perform: a missing provider API key
// (it must not fabricate a secret) is surfaced as a MANUAL finding that carries
// EXACT operator steps in Remediation — never a bare "needs your action". It also
// pins the DKIM enable dedupe: DKIM-enabled-without-require-valid appears once, as a
// repairable enable, not duplicated as a manual posture warning.
func TestSecurityDomain_ResidualManualCarriesRemediation(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	secrets := filepath.ToSlash(filepath.Join(home, "secrets"))
	// Sandbox + rate limiting on (so they don't add findings), DKIM on but not
	// requiring valid, and NO provider key.
	path := writeTempSecurityConfig(t, "[security.filesystem]\nscript_allowed_paths = [\""+secrets+"\"]\n\n[sandbox]\nenabled = true\n\n[rate_limit]\nenabled = true\nrequests_per_window = 100\n\n[dkim]\nenabled = true\n")

	cfg := &core.Config{}
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{filepath.Join(home, "secrets")}
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Sandbox.Enabled = true
	cfg.RateLimit.Enabled = true
	cfg.DKIM.Enabled = true
	cfg.Wallet.Path = filepath.Join(home, "no-wallet.json")
	// No cfg.Providers -> AuditPosture warns "Provider API keys".

	d := securityDomain{cfg: cfg, path: path}
	rep, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}

	// The missing-key finding is manual and MUST carry exact remediation steps.
	var keyFinding *Action
	for i := range rep.Proposed {
		if strings.Contains(rep.Proposed[i].Summary, "Provider API keys") {
			keyFinding = &rep.Proposed[i]
		}
	}
	if keyFinding == nil {
		t.Fatalf("expected a Provider API keys manual finding, got %+v", rep.Proposed)
	}
	if strings.TrimSpace(keyFinding.Remediation) == "" {
		t.Fatalf("manual finding must carry exact remediation steps, not dead-end: %+v", keyFinding)
	}
	if !strings.Contains(keyFinding.Remediation, "roboticus") {
		t.Fatalf("remediation should give a concrete roboticus command: %q", keyFinding.Remediation)
	}

	// Inbound sender authentication is never offered as a repairable enable. The config
	// here is HALF configured: dkim.enabled is on, channels.email.authserv_id is unset,
	// so no sender is authenticated. The mechanic cannot close that itself, because the
	// missing value is the identity of the operator's own mail provider. So it must
	// surface a MANUAL finding, and like every manual finding it must carry real
	// operator steps rather than a dead-end.
	if actionsMatching(rep.Proposed, "dkim.require_valid") != nil {
		t.Fatalf("dkim.require_valid must not be offered as a repair; it does not authenticate anybody, got %+v", rep.Proposed)
	}
	var authFinding *Action
	for i := range rep.Proposed {
		if strings.Contains(strings.ToLower(rep.Proposed[i].Summary), "inbound sender authentication") {
			authFinding = &rep.Proposed[i]
		}
	}
	if authFinding == nil {
		t.Fatalf("expected a manual finding telling the operator inbound sender authentication is half configured, got %+v", rep.Proposed)
	}
	if strings.TrimSpace(authFinding.Remediation) == "" {
		t.Fatalf("the inbound sender authentication finding must carry operator steps, not dead-end: %+v", authFinding)
	}
	for _, want := range []string{"authserv_id", "dkim.enabled", "allowed_senders"} {
		if !strings.Contains(authFinding.Remediation, want) {
			t.Fatalf("remediation must name %q, the setting the operator has to act on: %q", want, authFinding.Remediation)
		}
	}
}

// TestSecurityDomain_ConfigPermsPerformedNotPunted proves the operator directive
// "nothing the mechanic can do itself should require manual action": a
// group/other-accessible config file is surfaced as an apply-on-confirm action (not
// a manual "chmod 600" remediation step), and confirmed apply actually restricts it
// to owner-only.
func TestSecurityDomain_ConfigPermsPerformedNotPunted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("config-file mode bits are POSIX-only")
	}
	ctx := context.Background()
	home := t.TempDir()
	secrets := filepath.ToSlash(filepath.Join(home, "secrets"))
	path := filepath.Join(home, "roboticus.toml")
	// sandbox + rate limiting on so config-perms is the only finding of interest.
	toml := "[security.filesystem]\nscript_allowed_paths = [\"" + secrets + "\"]\n\n[sandbox]\nenabled = true\n\n[rate_limit]\nenabled = true\nrequests_per_window = 100\n"
	if err := os.WriteFile(path, []byte(toml), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil { // force broad perms regardless of umask
		t.Fatalf("chmod: %v", err)
	}

	cfg := &core.Config{}
	cfg.Security.Filesystem.ScriptAllowedPaths = []string{filepath.Join(home, "secrets")}
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Sandbox.Enabled = true
	cfg.RateLimit.Enabled = true
	cfg.Providers = map[string]core.ProviderConfig{"deepseek": {APIKeyRef: "ref"}}
	cfg.Wallet.Path = filepath.Join(home, "no-wallet.json")

	d := securityDomain{cfg: cfg, path: path}

	// Propose: config-perms is a repairable apply-on-confirm action, NOT a manual
	// remediation step, and not duplicated as a manual "Config file permissions".
	prop, err := d.Repair(ctx, false)
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	cp := actionsMatching(prop.Proposed, "config_file_permissions")
	if len(cp) != 1 {
		t.Fatalf("expected exactly one repairable config_file_permissions action, got %+v", prop.Proposed)
	}
	if !strings.Contains(cp[0].Reversal, "applied on confirmation") {
		t.Fatalf("config perms must be an apply-on-confirm action, not a manual step: %+v", cp[0])
	}
	if strings.TrimSpace(cp[0].Remediation) != "" || actionMentions(prop.Proposed, "chmod 600") {
		t.Fatalf("config perms must be PERFORMED, not punted as a chmod remediation step: %+v", prop.Proposed)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Fatalf("propose mode must not chmod; perm now %o", info.Mode().Perm())
	}

	// Apply: the mechanic performs the chmod to owner-only.
	appl, err := d.Repair(ctx, true)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("apply must restrict config to 0600; perm now %o", info.Mode().Perm())
	}
	if !actionMentions(appl.Applied, "config_file_permissions") {
		t.Fatalf("apply must report the performed chmod as an applied action, got %+v", appl.Applied)
	}
}

// actionsMatching returns the proposed actions whose summary contains substr.
func actionsMatching(actions []Action, substr string) []Action {
	var out []Action
	for _, a := range actions {
		if strings.Contains(a.Summary, substr) {
			out = append(out, a)
		}
	}
	return out
}
