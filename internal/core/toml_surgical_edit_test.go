package core

import (
	"os"
	"strings"
	"testing"
)

// commentedInvalidTOML carries hand-authored comments, deliberate field ordering,
// and unrelated keys ALONGSIDE the values the config/security repairers heal:
//   - an invalid threat_caution_ceiling (config repair: SET scalar)
//   - an invalid allowlist_authority (config repair: SET scalar)
//   - a fail-open sandbox (security repair: SET bool deny_on_empty_allowlist)
//   - a blank script_allowed_paths entry (security repair: REMOVE blank array element)
//
// A struct-rewrite (MarshalTOML) drops every comment and reorders fields; the
// surgical editor must leave all of these BYTE-IDENTICAL except the healed
// values. The exact comment strings below are grepped out of the rewritten file
// to prove preservation.
const commentedInvalidTOML = `# Roboticus operator config — DO NOT lose these notes.
# Top-of-file banner comment.

[security]
# our threat ceiling policy: keep it tight
threat_caution_ceiling = "medium" # legacy UI value, must heal to External
allowlist_authority = "None" # phantom value, heal to Peer
trusted_authority = "Operator" # intentional, leave alone

[security.filesystem]
script_allowed_paths = ["/etc/secrets", "", "/var/keys"] # blank entry is an accident
deny_on_empty_allowlist = false # FAIL OPEN — must tighten to true
tool_allowed_paths = ["/"] # overbroad but operator's call; leave it

[sandbox]
enabled = true
allowed_paths = []

# trailing operator note, keep me too
`

// preservedComments are the exact operator comment lines that MUST survive a
// surgical rewrite. If any is missing from the post-rewrite file, the edit
// struct-serialized (or otherwise dropped comments) and the test fails RED.
var preservedComments = []string{
	"# Roboticus operator config — DO NOT lose these notes.",
	"# Top-of-file banner comment.",
	"# our threat ceiling policy: keep it tight",
	"# intentional, leave alone",
	"# overbroad but operator's call; leave it",
	"# trailing operator note, keep me too",
}

// assertCommentsPreserved fails if any required operator comment is missing.
func assertCommentsPreserved(t *testing.T, content string) {
	t.Helper()
	for _, c := range preservedComments {
		if !strings.Contains(content, c) {
			t.Fatalf("comment not preserved by surgical rewrite: %q\n--- file ---\n%s", c, content)
		}
	}
}

// TestApplyConfigRepairs_PreservesComments proves the config-repair apply path
// heals the invalid ceiling + authority while leaving every operator comment,
// the field ordering, and unrelated keys byte-preserved, and that the result
// still passes Validate(). A MarshalTOML struct-rewrite would drop the comments
// = RED.
func TestApplyConfigRepairs_PreservesComments(t *testing.T) {
	path := writeTempConfig(t, commentedInvalidTOML)

	applied, backupPath, err := ApplyConfigRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplyConfigRepairs: %v", err)
	}
	if len(applied) != 2 {
		t.Fatalf("expected 2 applied config repairs; got %+v", applied)
	}
	if backupPath == "" {
		t.Fatalf("expected a backup path")
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read rewritten config: %v", err)
	}
	content := string(out)

	// (a) values healed.
	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("reload healed config: %v", err)
	}
	if cfg.Security.ThreatCautionCeiling != DefaultThreatCautionCeiling {
		t.Fatalf("ceiling not healed: %q", cfg.Security.ThreatCautionCeiling)
	}
	if cfg.Security.AllowlistAuthority != "Peer" {
		t.Fatalf("authority not healed: %q", cfg.Security.AllowlistAuthority)
	}

	// (b) file passes Validate (load already heals in memory; assert raw too).
	raw, _, err := rawPersistedConfig(path)
	if err != nil {
		t.Fatalf("re-parse rewritten config: %v", err)
	}
	if err := raw.Validate(); err != nil {
		t.Fatalf("rewritten config fails Validate(): %v", err)
	}

	// (c) operator comments + unrelated keys byte-preserved.
	assertCommentsPreserved(t, content)
	if !strings.Contains(content, `trusted_authority = "Operator"`) {
		t.Fatalf("unrelated key trusted_authority not preserved:\n%s", content)
	}
	if !strings.Contains(content, `tool_allowed_paths = ["/"]`) {
		t.Fatalf("unrelated key tool_allowed_paths not preserved:\n%s", content)
	}
	// The healed value must actually be on disk (not just in the in-memory load).
	if !strings.Contains(content, `threat_caution_ceiling = "External"`) {
		t.Fatalf("healed ceiling value not written surgically:\n%s", content)
	}
	if !strings.Contains(content, `allowlist_authority = "Peer"`) {
		t.Fatalf("healed authority value not written surgically:\n%s", content)
	}
}

// commentedSecurityTOML carries operator comments + unrelated keys alongside ONLY
// security-repairable issues (a fail-open sandbox and a blank script_allowed_paths
// entry) and a VALID ceiling, so the security-repaired result must pass
// Validate(). The overbroad "/" allowlist is a manual finding left untouched.
const commentedSecurityTOML = `# Security posture — keep these notes.
[security]
threat_caution_ceiling = "Peer" # valid, leave alone

[security.filesystem]
script_allowed_paths = ["/etc/secrets", "", "/var/keys"] # blank entry is an accident
deny_on_empty_allowlist = false # FAIL OPEN — must tighten to true
tool_allowed_paths = ["/"] # overbroad but operator's call; leave it

[sandbox]
enabled = true
allowed_paths = []

[rate_limit]
enabled = true # already on; isolates this test from the enable repairs
requests_per_window = 100
# trailing security note, keep me
`

// securityPreservedComments are the exact comment lines the security-repair
// rewrite must keep.
var securityPreservedComments = []string{
	"# Security posture — keep these notes.",
	"# valid, leave alone",
	"# overbroad but operator's call; leave it",
	"# trailing security note, keep me",
}

// TestApplySecurityRepairs_PreservesComments proves the security-repair apply
// path tightens the fail-open sandbox + removes the blank script_allowed_paths entry
// while leaving every operator comment + unrelated key byte-preserved, with the
// result passing Validate(). RED under a struct-rewrite.
func TestApplySecurityRepairs_PreservesComments(t *testing.T) {
	path := writeTempConfig(t, commentedSecurityTOML)

	applied, backupPath, err := ApplySecurityRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplySecurityRepairs: %v", err)
	}
	if len(applied) != 2 {
		t.Fatalf("expected 2 applied security repairs; got %+v", applied)
	}
	if backupPath == "" {
		t.Fatalf("expected a backup path")
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read rewritten config: %v", err)
	}
	content := string(out)

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("reload repaired config: %v", err)
	}
	// Tighten applied.
	if !cfg.Security.Filesystem.DenyOnEmptyAllowlist {
		t.Fatalf("sandbox not failed closed on disk")
	}
	// Normalize applied: blank gone, real entries preserved in order.
	got := cfg.Security.Filesystem.ScriptAllowedPaths
	if len(got) != 2 || got[0] != "/etc/secrets" || got[1] != "/var/keys" {
		t.Fatalf("blank entry not normalized (or real entries dropped/reordered): %+v", got)
	}

	raw, _, err := rawPersistedConfig(path)
	if err != nil {
		t.Fatalf("re-parse rewritten config: %v", err)
	}
	if err := raw.Validate(); err != nil {
		t.Fatalf("rewritten config fails Validate(): %v", err)
	}

	for _, c := range securityPreservedComments {
		if !strings.Contains(content, c) {
			t.Fatalf("security comment not preserved: %q\n%s", c, content)
		}
	}
	if !strings.Contains(content, `deny_on_empty_allowlist = true`) {
		t.Fatalf("tighten not written surgically:\n%s", content)
	}
	// The overbroad allowlist (manual, untouched) must be byte-preserved.
	if !strings.Contains(content, `tool_allowed_paths = ["/"]`) {
		t.Fatalf("manual overbroad allowlist not preserved:\n%s", content)
	}
	// The unrelated ceiling key must be untouched (security repair must not alter
	// unrelated config keys).
	if !strings.Contains(content, `threat_caution_ceiling = "Peer"`) {
		t.Fatalf("security repair must not touch the ceiling key:\n%s", content)
	}
}
