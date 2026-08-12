package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTempConfig writes raw TOML to a throwaway config file under t.TempDir and
// returns its path. Tests use this so the config-repairer only ever touches a
// disposable file, never ~/.roboticus or ~/.roboticus-dev.
func writeTempConfig(t *testing.T, toml string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "roboticus.toml")
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	return path
}

const invalidSecurityTOML = `
[security]
threat_caution_ceiling = "medium"
allowlist_authority = "None"
`

// TestProposedConfigRepairs_DetectsInvalid proves the single-source detector
// surfaces BOTH an invalid ceiling and an invalid authority from a persisted
// TOML, reporting the current invalid value and the healed proposal — without
// mutating the file. This is what the mechanic shows the operator before any
// rewrite, so the proposed values must match the heal primitives exactly.
func TestProposedConfigRepairs_DetectsInvalid(t *testing.T) {
	path := writeTempConfig(t, invalidSecurityTOML)

	repairs, err := ProposedConfigRepairs(path)
	if err != nil {
		t.Fatalf("ProposedConfigRepairs: %v", err)
	}

	got := map[string]ConfigRepair{}
	for _, r := range repairs {
		got[r.Field] = r
	}

	ceiling, ok := got["security.threat_caution_ceiling"]
	if !ok {
		t.Fatalf("expected ceiling repair; got %+v", repairs)
	}
	if ceiling.Current != "medium" || ceiling.Proposed != DefaultThreatCautionCeiling {
		t.Fatalf("ceiling repair wrong: %+v (want current=medium proposed=%s)", ceiling, DefaultThreatCautionCeiling)
	}

	authority, ok := got["security.allowlist_authority"]
	if !ok {
		t.Fatalf("expected allowlist_authority repair; got %+v", repairs)
	}
	if authority.Current != "None" || authority.Proposed != "Peer" {
		t.Fatalf("authority repair wrong: %+v (want current=None proposed=Peer)", authority)
	}

	// The detector must be pure: the on-disk file is unchanged.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("re-read config: %v", err)
	}
	if string(after) != invalidSecurityTOML {
		t.Fatalf("detector mutated the config file")
	}
}

// TestProposedConfigRepairs_ValidIsEmpty proves a valid persisted config yields
// no repairs — the detector reports only genuinely invalid persisted values.
func TestProposedConfigRepairs_ValidIsEmpty(t *testing.T) {
	path := writeTempConfig(t, "[security]\nthreat_caution_ceiling = \"Peer\"\nallowlist_authority = \"Peer\"\n")

	repairs, err := ProposedConfigRepairs(path)
	if err != nil {
		t.Fatalf("ProposedConfigRepairs: %v", err)
	}
	if len(repairs) != 0 {
		t.Fatalf("expected no repairs for valid config; got %+v", repairs)
	}
}

// TestApplyConfigRepairs_ConfirmRewrites proves the confirmed apply path backs
// up the original TOML (the .bak exists and contains the original bytes) and
// rewrites the config so it now PASSES Validate() and ProposedConfigRepairs is
// then empty. This is the durable write-back the whole task exists to deliver:
// the invalid value must no longer be persisted.
func TestApplyConfigRepairs_ConfirmRewrites(t *testing.T) {
	path := writeTempConfig(t, invalidSecurityTOML)

	applied, backupPath, err := ApplyConfigRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplyConfigRepairs(confirmed): %v", err)
	}
	if len(applied) != 2 {
		t.Fatalf("expected 2 applied repairs; got %+v", applied)
	}
	if backupPath == "" {
		t.Fatalf("expected a backup path on confirmed apply")
	}

	// The .bak must exist and contain the ORIGINAL invalid bytes (reversible).
	backup, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(backup) != invalidSecurityTOML {
		t.Fatalf("backup does not contain original config; got:\n%s", backup)
	}

	// The rewritten config must now validate and carry the healed values.
	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("reload healed config: %v", err)
	}
	if cfg.Security.ThreatCautionCeiling != DefaultThreatCautionCeiling {
		t.Fatalf("ceiling not healed on disk: %q", cfg.Security.ThreatCautionCeiling)
	}
	if cfg.Security.AllowlistAuthority != "Peer" {
		t.Fatalf("authority not healed on disk: %q", cfg.Security.AllowlistAuthority)
	}

	// Re-running the detector against the rewritten file must find nothing left.
	repairs, err := ProposedConfigRepairs(path)
	if err != nil {
		t.Fatalf("ProposedConfigRepairs after apply: %v", err)
	}
	if len(repairs) != 0 {
		t.Fatalf("expected no remaining repairs after apply; got %+v", repairs)
	}
}

// TestApplyConfigRepairs_DeclineIsNoOp proves a declined apply (confirmed=false)
// leaves the TOML byte-for-byte unchanged and writes NO backup. Prompt-first is
// mandatory: the mechanic must never rewrite without confirmation.
func TestApplyConfigRepairs_DeclineIsNoOp(t *testing.T) {
	path := writeTempConfig(t, invalidSecurityTOML)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}

	applied, backupPath, err := ApplyConfigRepairs(path, false)
	if err != nil {
		t.Fatalf("ApplyConfigRepairs(declined): %v", err)
	}
	if backupPath != "" {
		t.Fatalf("declined apply must not write a backup; got %q", backupPath)
	}
	// It still reports what WOULD be repaired so the caller can message the user.
	if len(applied) != 2 {
		t.Fatalf("expected declined apply to report 2 would-be repairs; got %+v", applied)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("re-read config: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("declined apply mutated the config file")
	}

	// No backups/ dir should have been created either.
	if entries, _ := os.ReadDir(filepath.Join(filepath.Dir(path), "backups")); len(entries) != 0 {
		t.Fatalf("declined apply created backup files: %v", entries)
	}
}

// TestProposedConfigRepairs_MissingFile proves an absent config yields no
// repairs and no error — there is nothing persisted to heal.
func TestProposedConfigRepairs_MissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "does-not-exist.toml")
	repairs, err := ProposedConfigRepairs(path)
	if err != nil {
		t.Fatalf("ProposedConfigRepairs(missing): %v", err)
	}
	if len(repairs) != 0 {
		t.Fatalf("expected no repairs for missing file; got %+v", repairs)
	}
}

// TestApplyConfigRepairs_ValidNoOp proves apply on an already-valid config does
// nothing (no backup, no rewrite) even when confirmed.
func TestApplyConfigRepairs_ValidNoOp(t *testing.T) {
	original := "[security]\nthreat_caution_ceiling = \"Peer\"\n"
	path := writeTempConfig(t, original)

	applied, backupPath, err := ApplyConfigRepairs(path, true)
	if err != nil {
		t.Fatalf("ApplyConfigRepairs(valid): %v", err)
	}
	if len(applied) != 0 || backupPath != "" {
		t.Fatalf("expected no-op on valid config; applied=%+v backup=%q", applied, backupPath)
	}
	after, _ := os.ReadFile(path)
	if !strings.Contains(string(after), "Peer") {
		t.Fatalf("valid config was altered: %s", after)
	}
}

// The retired bare "bundled" embedding-engine token is offered a prompt-first rewrite to the
// canonical bundled-llama.cpp, carrying a deprecation Reason; the canonical value proposes nothing.
func TestProposedConfigRepairs_MigratesLegacyBundledEngine(t *testing.T) {
	path := writeTempConfig(t, "[memory]\nembedding_engine = \"bundled\"\n")
	repairs, err := ProposedConfigRepairs(path)
	if err != nil {
		t.Fatal(err)
	}
	var got *ConfigRepair
	for i := range repairs {
		if repairs[i].Field == "memory.embedding_engine" {
			got = &repairs[i]
		}
	}
	if got == nil {
		t.Fatalf("legacy \"bundled\" engine not proposed for rewrite; repairs=%+v", repairs)
	}
	if got.Proposed != BundledRuntimeName || got.Current != "bundled" {
		t.Errorf("proposal = %q -> %q, want \"bundled\" -> %q", got.Current, got.Proposed, BundledRuntimeName)
	}
	if got.Reason == "" {
		t.Error("migration must carry a deprecation Reason for the operator")
	}

	applied, backup, err := ApplyConfigRepairs(path, true)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if backup == "" || len(applied) == 0 {
		t.Fatalf("apply did not rewrite/back up: applied=%d backup=%q", len(applied), backup)
	}
	reparsed, _ := LoadConfigFromFile(path)
	if reparsed.Memory.EmbeddingEngine != BundledRuntimeName {
		t.Errorf("after apply, embedding_engine = %q, want %q", reparsed.Memory.EmbeddingEngine, BundledRuntimeName)
	}

	// The canonical value proposes nothing.
	canon := writeTempConfig(t, "[memory]\nembedding_engine = \"bundled-llama.cpp\"\n")
	for _, r := range mustRepairs(t, canon) {
		if r.Field == "memory.embedding_engine" {
			t.Errorf("canonical value should not be proposed for rewrite: %+v", r)
		}
	}
}

func mustRepairs(t *testing.T, path string) []ConfigRepair {
	t.Helper()
	r, err := ProposedConfigRepairs(path)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
