package core

import (
	"os"
	"strings"
	"testing"
)

// An unreadable key is COMMENTED, not deleted, and the file still loads.
//
// THE DEFECT THIS CLOSES (KOP-91 (#324)): a typo'd, removed or renamed key sits in the operator's config
// looking configured and doing nothing, because toml.Unmarshal drops anything matching no struct
// field. Detection landed earlier; this is the repair.
//
// Comment rather than delete: the key is the operator's INTENT, and intent survives a version where
// the setting does not. A renamed knob is usually meant to be re-set under its new name and a typo is
// meant to be corrected -- deleting the line throws that away silently.
func TestCommentOutUnsupportedKeys_CommentsRatherThanDeletes(t *testing.T) {
	path := writeTempConfig(t, "[agent]\nname = \"duncan\"\nnmae = \"typo\"\n\n[server]\nport = 18789\n")

	commented, backup, err := CommentOutUnsupportedKeys(path, true)
	if err != nil {
		t.Fatalf("CommentOutUnsupportedKeys: %v", err)
	}
	if len(commented) != 1 || commented[0] != "agent.nmae" {
		t.Fatalf("commented = %v, want [agent.nmae]", commented)
	}
	if backup == "" {
		t.Error("no backup was taken before rewriting the operator's config")
	}

	out := readConfigFile(t, path)
	if !strings.Contains(out, "# nmae = \"typo\"") {
		t.Errorf("the key was not commented out:\n%s", out)
	}
	if !strings.Contains(out, unsupportedKeyMarker) {
		t.Error("the commented line carries no marker, so an operator cannot tell why it was commented")
	}
	// The VALUE must survive: that is the whole point of commenting rather than deleting.
	if !strings.Contains(out, "typo") {
		t.Error("the operator's value was destroyed rather than preserved")
	}
	// Supported keys are untouched.
	for _, keep := range []string{"name = \"duncan\"", "port = 18789"} {
		if !strings.Contains(out, keep) {
			t.Errorf("a SUPPORTED key was altered; %q is gone:\n%s", keep, out)
		}
	}
	// And the result is now clean.
	rest, err := UnsupportedConfigKeys([]byte(out))
	if err != nil {
		t.Fatalf("re-scan: %v", err)
	}
	if len(rest) != 0 {
		t.Errorf("unsupported keys remain after the repair: %v", rest)
	}
}

// confirmed=false must NOT write. Mutating an operator's config is theirs to confirm, and this is the
// mode a propose-only pass runs in.
func TestCommentOutUnsupportedKeys_ProposeModeDoesNotWrite(t *testing.T) {
	const original = "[agent]\nname = \"duncan\"\nnmae = \"typo\"\n"
	path := writeTempConfig(t, original)

	keys, backup, err := CommentOutUnsupportedKeys(path, false)
	if err != nil {
		t.Fatalf("CommentOutUnsupportedKeys: %v", err)
	}
	if len(keys) != 1 {
		t.Errorf("propose mode did not report the key: %v", keys)
	}
	if backup != "" {
		t.Error("propose mode took a backup, which means it was preparing to write")
	}
	if got := readConfigFile(t, path); got != original {
		t.Errorf("propose mode MODIFIED the config:\n%s", got)
	}
}

// Re-running must be idempotent: a second pass must not produce "## key" or a second marker.
func TestCommentOutUnsupportedKeys_IsIdempotent(t *testing.T) {
	path := writeTempConfig(t, "[agent]\nname = \"duncan\"\nnmae = \"typo\"\n")

	if _, _, err := CommentOutUnsupportedKeys(path, true); err != nil {
		t.Fatalf("first pass: %v", err)
	}
	first := readConfigFile(t, path)
	if _, _, err := CommentOutUnsupportedKeys(path, true); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if second := readConfigFile(t, path); second != first {
		t.Errorf("a second pass changed the file again:\nfirst:\n%s\nsecond:\n%s", first, second)
	}
}

// A clean config is a no-op: no backup, no write, nothing reported.
func TestCommentOutUnsupportedKeys_CleanConfigIsUntouched(t *testing.T) {
	const original = "[agent]\nname = \"duncan\"\n"
	path := writeTempConfig(t, original)

	keys, backup, err := CommentOutUnsupportedKeys(path, true)
	if err != nil {
		t.Fatalf("CommentOutUnsupportedKeys: %v", err)
	}
	if len(keys) != 0 || backup != "" {
		t.Errorf("a clean config produced work: keys=%v backup=%q", keys, backup)
	}
	if got := readConfigFile(t, path); got != original {
		t.Errorf("a clean config was rewritten:\n%s", got)
	}
}

func readConfigFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A whole unknown TABLE is commented with its body, never header-only, and a nested one is handled.
//
// THE DEFECT THIS CLOSES: removing a config section (for example [revenue] or [self_funding.tax])
// leaves old configs with a whole inert table. Commenting only the header re-parents the table's keys
// onto the table ABOVE it: here [revenue]'s `enabled = true` became tier_adapt.enabled = true and
// switched a feature on that the operator never enabled. That edit still parses and validates, so the
// re-check cannot catch it. A dotted header such as [self_funding.tax] was not matched at all, and
// the whole repair aborted. An empty parent header ([self_funding] above [self_funding.tax]) reports
// both tables; commenting the parent also comments the child, and the child must then count as done.
func TestCommentOutUnsupportedKeys_CommentsWholeTables(t *testing.T) {
	path := writeTempConfig(t, "[tier_adapt]\nt3_t4_passthrough = true\n\n[revenue]\nenabled = true\ntax_rate = 0.1\n\n[self_funding]\n[self_funding.tax]\nenabled = true\nrate = 0.05\n\n[server]\nport = 18789\n")

	if _, _, err := CommentOutUnsupportedKeys(path, true); err != nil {
		t.Fatalf("CommentOutUnsupportedKeys: %v", err)
	}
	out := readConfigFile(t, path)

	cfg, err := LoadConfigFromFile(path)
	if err != nil {
		t.Fatalf("the repaired config does not load: %v\n%s", err, out)
	}
	if cfg.TierAdapt.Enabled {
		t.Errorf("an inert table's key was re-parented onto the table above it and enabled tier_adapt:\n%s", out)
	}
	if cfg.Server.Port != 18789 {
		t.Errorf("the table after the inert ones was damaged: port = %d\n%s", cfg.Server.Port, out)
	}
	rest, err := UnsupportedConfigKeys([]byte(out))
	if err != nil {
		t.Fatalf("re-scan: %v", err)
	}
	if len(rest) != 0 {
		t.Errorf("unsupported keys remain after the repair: %v\n%s", rest, out)
	}
	// The operator's values survive, commented.
	for _, kept := range []string{"# [revenue]", "# tax_rate = 0.1", "# [self_funding.tax]", "# rate = 0.05"} {
		if !strings.Contains(out, kept) {
			t.Errorf("%q is not preserved as a comment:\n%s", kept, out)
		}
	}
}

// An unsupported key inside a sub-table ([providers.anthropic]) is found under that sub-table.
//
// THE DEFECT THIS CLOSES: the line editor took the FIRST path segment as the table, so it looked
// for `anthropic.cost_per_input_token` under [providers], found nothing, and aborted the whole repair.
// Keyed provider tables are the normal layout, so one retired per-provider key blocked every other
// cleanup in the file.
func TestCommentOutUnsupportedKeys_FindsKeysInSubTables(t *testing.T) {
	path := writeTempConfig(t, "[providers]\n[providers.anthropic]\nurl = \"https://api.anthropic.com\"\ncost_per_input_token = 0.1\n\n[server]\nport = 18789\n")

	commented, _, err := CommentOutUnsupportedKeys(path, true)
	if err != nil {
		t.Fatalf("CommentOutUnsupportedKeys: %v", err)
	}
	if len(commented) != 1 || commented[0] != "providers.anthropic.cost_per_input_token" {
		t.Fatalf("commented = %v", commented)
	}
	out := readConfigFile(t, path)
	if !strings.Contains(out, "# cost_per_input_token = 0.1") || !strings.Contains(out, "\nurl = ") {
		t.Errorf("wrong line commented:\n%s", out)
	}
}
