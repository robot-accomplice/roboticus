package core

import (
	"os"
	"strings"
	"testing"
)

// SetLocalChatHostCtxSize is the ACT primitive for the autonomic memory-pressure repair.
// It must write the new integer bare (not quoted), preserve the operator's comments and
// sibling keys, back up the original, and leave a valid config on disk.
func TestSetLocalChatHostCtxSize(t *testing.T) {
	path := writeTempConfig(t, "[models.local_chat_host]\n# operator: pinned window\nctx_size = 16384\nenable = true\n")

	backup, err := SetLocalChatHostCtxSize(path, 8192)
	if err != nil {
		t.Fatalf("SetLocalChatHostCtxSize: %v", err)
	}
	if backup == "" {
		t.Fatal("a backup path must be returned (Rule 14 reversal)")
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("backup file must exist at %s: %v", backup, err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read rewritten config: %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "ctx_size = 8192") {
		t.Fatalf("ctx_size not rewritten to the bare integer:\n%s", got)
	}
	if strings.Contains(got, "ctx_size = 16384") {
		t.Fatalf("old ctx_size still present:\n%s", got)
	}
	// Comments and sibling keys survive the surgical edit.
	if !strings.Contains(got, "# operator: pinned window") || !strings.Contains(got, "enable = true") {
		t.Fatalf("surgical edit must preserve comments + siblings:\n%s", got)
	}

	// The rewritten config re-parses (surgicalRewriteConfig validates + restores on failure).
	reparsed := DefaultConfig()
	if err := tomlUnmarshal(out, &reparsed); err != nil {
		t.Fatalf("rewritten config must be valid TOML: %v", err)
	}
	if reparsed.Models.LocalChatHost.CtxSize != 8192 {
		t.Fatalf("parsed ctx_size = %d, want 8192", reparsed.Models.LocalChatHost.CtxSize)
	}
}

// The autonomic case: ctx_size is UNSET (AUTO) on the RAM-tight hosts this repair
// targets, so the setter must INSERT it, creating the table if absent — not error.
func TestSetLocalChatHostCtxSize_InsertsWhenAbsent(t *testing.T) {
	// A config with no [models.local_chat_host] table at all.
	path := writeTempConfig(t, "[models]\nprimary = \"deepseek-chat\"\n")

	if _, err := SetLocalChatHostCtxSize(path, 6144); err != nil {
		t.Fatalf("SetLocalChatHostCtxSize (insert): %v", err)
	}
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	reparsed := DefaultConfig()
	if err := tomlUnmarshal(out, &reparsed); err != nil {
		t.Fatalf("inserted config must be valid TOML: %v\n%s", err, out)
	}
	if reparsed.Models.LocalChatHost.CtxSize != 6144 {
		t.Fatalf("inserted ctx_size = %d, want 6144\n%s", reparsed.Models.LocalChatHost.CtxSize, out)
	}
	// The sibling [models].primary is untouched.
	if reparsed.Models.Primary != "deepseek-chat" {
		t.Fatalf("insert must not disturb siblings, got primary=%q", reparsed.Models.Primary)
	}
}
