package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestDropSupersededBrowserReads proves only the MOST RECENT browser_read_page keeps its content;
// earlier reads collapse to the stub (their refs are stale), while the action trail and non-browser
// messages are untouched, and the session history is not mutated.
func TestDropSupersededBrowserReads(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "submit a listing form"},
		{Role: "tool", Name: "browser_read_page", ToolCallID: "r1", Content: "PAGE ONE big content with [e1] link"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunc{Name: "browser_click", Arguments: `{"ref":"e1"}`}}}},
		{Role: "tool", Name: "browser_click", ToolCallID: "c1", Content: "Clicked ref e1."},
		{Role: "tool", Name: "browser_read_page", ToolCallID: "r2", Content: "PAGE TWO big content with [e7] Apply"},
	}
	out := dropSupersededBrowserReads(msgs)

	if !strings.Contains(out[1].Content, "superseded") {
		t.Fatalf("the earlier read must be stubbed: %q", out[1].Content)
	}
	if strings.Contains(out[1].Content, "PAGE ONE") {
		t.Fatalf("stale page content must be dropped: %q", out[1].Content)
	}
	if out[4].Content != "PAGE TWO big content with [e7] Apply" {
		t.Fatalf("the most recent read must keep its content: %q", out[4].Content)
	}
	if out[3].Content != "Clicked ref e1." {
		t.Fatalf("the action trail must be untouched: %q", out[3].Content)
	}
	// session history (the input slice) must NOT be mutated
	if msgs[1].Content != "PAGE ONE big content with [e1] link" {
		t.Fatalf("input slice was mutated: %q", msgs[1].Content)
	}
}

// TestDropSupersededBrowserReads_MCPFallbackPath proves the purge also collapses superseded MCP
// browser snapshots (the Playwright fallback returns a full page snapshot per action), so falling back
// to Playwright cannot overflow the context the way it did on the prod run: only the latest snapshot
// keeps content, a large earlier one is stubbed, and a SHORT MCP browser ack (below the snapshot
// floor) is left alone.
func TestDropSupersededBrowserReads_MCPFallbackPath(t *testing.T) {
	bigA := "PLAYWRIGHT SNAPSHOT A " + strings.Repeat("aria/button/link ", 200)
	bigB := "PLAYWRIGHT SNAPSHOT B " + strings.Repeat("aria/button/link ", 200)
	msgs := []llm.Message{
		{Role: "user", Content: "submit a listing form"},
		{Role: "tool", Name: "mcp__playwright__browser_navigate", ToolCallID: "n1", Content: bigA},
		{Role: "tool", Name: "mcp__playwright__browser_close", ToolCallID: "x1", Content: "closed tab"},
		{Role: "tool", Name: "mcp__playwright__browser_snapshot", ToolCallID: "s1", Content: bigB},
	}
	out := dropSupersededBrowserReads(msgs)

	if strings.Contains(out[1].Content, "SNAPSHOT A") || !strings.Contains(out[1].Content, "superseded") {
		t.Fatalf("earlier MCP snapshot must be collapsed: %q", out[1].Content)
	}
	if out[3].Content != bigB {
		t.Fatalf("latest MCP snapshot must keep its content")
	}
	if out[2].Content != "closed tab" {
		t.Fatalf("a short MCP browser ack (below the snapshot floor) must be untouched: %q", out[2].Content)
	}
}
