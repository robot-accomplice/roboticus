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
