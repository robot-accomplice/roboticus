package pipeline

import (
	"slices"
	"testing"

	"roboticus/internal/llm"
)

func defNamed(n string) llm.ToolDef {
	return llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: n}}
}

func toolNames(defs []llm.ToolDef) []string {
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Function.Name)
	}
	return out
}

// TestFocusedWebRead_HonoursThePinSet is the last link in the record-as-you-go chain.
//
// A pin means "this turn REQUIRES this capability; the ranker must not drop it". The focused
// web-read filter dropped pinned tools anyway, because it kept only web-read tools plus
// request_tools and took no pin set at all - while the sibling filter on the very next line,
// filterToolDefsForPolicy, receives pinSet from the same call site.
//
// MEASURED CONSEQUENCE (2026-08-10): the KOP-96 (#330) surface was thirteen tools, every one read or
// actuate, with nothing able to persist. The pruner pinned write_file; this filter removed it
// moments later; the recording obligation then correctly declined to fire because no persistence
// tool was selected; and the workflow ran 97 react turns and banked nothing.
//
// Same shape as the whole day: two things decide "which tools ship", one honours pins and one does
// not, and the disagreement is silent.
func TestFocusedWebRead_HonoursThePinSet(t *testing.T) {
	defs := []llm.ToolDef{
		defNamed("browser_read_page"),
		defNamed("write_file"),
		defNamed("request_tools"),
		defNamed("recall_memory"),
	}
	pinSet := map[string]struct{}{"write_file": {}}

	kept, _ := filterToolDefsForFocusedWebRead(defs, pinSet)
	names := toolNames(kept)

	if !slices.Contains(names, "write_file") {
		t.Errorf("a PINNED tool was dropped by the focused web-read filter; a pin exists precisely "+
			"to survive relevance filtering. kept=%v", names)
	}
	if !slices.Contains(names, "browser_read_page") || !slices.Contains(names, "request_tools") {
		t.Errorf("the focused profile must still keep web-read tools and request_tools; kept=%v", names)
	}
}

// The profile must still focus: an UNPINNED off-profile tool is dropped as before, or the pin
// exception becomes a hole that defeats the envelope.
func TestFocusedWebRead_StillDropsUnpinnedOffProfileTools(t *testing.T) {
	defs := []llm.ToolDef{defNamed("browser_read_page"), defNamed("recall_memory")}
	kept, removed := filterToolDefsForFocusedWebRead(defs, nil)
	if slices.Contains(toolNames(kept), "recall_memory") {
		t.Error("an unpinned memory tool must still be dropped by the focused web-read envelope")
	}
	if removed != 1 {
		t.Errorf("removed count must stay accurate for the pruning stats; got %d", removed)
	}
}

// TestFocusedWebRead_KeepsWebActuateToolsInOrder verifies KOP-83: interactive web
// turns on the focused web-read profile retain OperationWebActuate tools (ranked
// right behind OperationWebRead) while still dropping unrelated tools.
func TestFocusedWebRead_KeepsWebActuateToolsInOrder(t *testing.T) {
	defs := []llm.ToolDef{
		defNamed("browser_click"),
		defNamed("browser_set_file_input"),
		defNamed("browser_read_page"),
		defNamed("recall_memory"),
	}
	kept, removed := filterToolDefsForFocusedWebRead(defs, nil)
	names := toolNames(kept)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1 (recall_memory)", removed)
	}
	if len(names) != 3 || names[0] != "browser_read_page" {
		t.Fatalf("expected browser_read_page first followed by actuation tools, got %v", names)
	}
	if !slices.Contains(names, "browser_click") || !slices.Contains(names, "browser_set_file_input") {
		t.Fatalf("expected OperationWebActuate tools to survive focused web-read filter, got %v", names)
	}
}
