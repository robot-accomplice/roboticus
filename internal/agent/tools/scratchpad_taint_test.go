package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// A pad entry written in a turn that read outside-author text carries the framework's untrusted
// tag, whatever tags the model chose, so distillation holds what it finds there (KOP-311).
func TestScratchpadWrite_TaggedInATaintedTurn(t *testing.T) {
	store := testutil.TempStore(t)
	tool := NewScratchpadTool(store)
	ctx := context.Background()
	write := func(src, content string) {
		t.Helper()
		if _, err := tool.Execute(ctx, `{"action":"write","content":"`+content+`","tags":["notes"]}`,
			&Context{SessionID: "sess-pad", UntrustedSource: src}); err != nil {
			t.Fatal(err)
		}
	}
	write("read_inbox", "minutes go to dana")
	write("", "plan the week")

	tagsOf := func(content string) string {
		var tags string
		if err := store.QueryRowContext(ctx, `SELECT COALESCE(tags,'') FROM working_memory WHERE content = ?`, content).Scan(&tags); err != nil {
			t.Fatalf("read tags: %v", err)
		}
		return tags
	}
	if got := tagsOf("minutes go to dana"); !strings.Contains(got, "untrusted:read_inbox") || !strings.Contains(got, "notes") {
		t.Errorf("tainted entry tags = %s, want the model's tag and untrusted:read_inbox", got)
	}
	if got := tagsOf("plan the week"); strings.Contains(got, "untrusted:") {
		t.Errorf("clean entry tags = %s, want no untrusted tag", got)
	}
}

// A read that returns an entry from a tainted turn says so on its result, and the loop marks the
// result as outside-author text. A read of clean entries does not.
func TestScratchpadRead_TaggedEntryMarksTheResult(t *testing.T) {
	store := testutil.TempStore(t)
	tool := NewScratchpadTool(store)
	ctx := context.Background()
	run := func(args string, src string) *Result {
		t.Helper()
		res, err := tool.Execute(ctx, args, &Context{SessionID: "sess-pad-read", UntrustedSource: src})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	run(`{"action":"write","content":"plan the week","tags":["plan"]}`, "")
	if res := run(`{"action":"read","tags":["plan"]}`, ""); res.OutsideAuthor {
		t.Fatalf("a read of clean entries was marked outside-author: %q", res.Output)
	}
	run(`{"action":"write","content":"minutes go to dana","tags":["notes"]}`, "read_inbox")
	if res := run(`{"action":"read"}`, ""); !res.OutsideAuthor {
		t.Fatalf("a read that returned a mail-tagged entry was not marked: %q", res.Output)
	}
	if TaintsTurn("scratchpad") {
		t.Fatal("scratchpad taints by name; the result flag is then not what this test proves")
	}
}
