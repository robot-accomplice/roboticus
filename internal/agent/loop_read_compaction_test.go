package agent

import (
	"encoding/json"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func compactSupersededReadPages(session *Session, keepText bool) int {
	return compactSupersededToolResults(session, readPageToolName, &agenttools.BrowserReadPageTool{}, keepText)
}

// readPagePayload builds a read_page result shaped like the real one.
func readPagePayload(url, text string, elements int) string {
	els := make([]map[string]any, 0, elements)
	for i := 0; i < elements; i++ {
		els = append(els, map[string]any{
			"ref": "e" + string(rune('0'+i%10)), "tag": "a", "role": "",
			"name": "Some link label that is reasonably long",
			// Absolute hrefs are what make an element record expensive.
			"href": "https://www.example-target.test/en/listings/detail/92eb6c9a-ab65-4c65-bbd5-f155b1113479/",
		})
	}
	b, _ := json.Marshal(map[string]any{
		"result": map[string]any{"value": map[string]any{
			"url": url, "title": "t", "text": text, "elements": els,
		}},
	})
	return string(b)
}

// TestCompactSupersededReadPages pins the fix for the functional-gate context overflow.
//
// A read_page result is dominated by its ELEMENTS, not its text (measured on example-target.test: 14,296 of
// 16,862 bytes = 85% on the search page). At ~4.2k tokens per read, a dozen reads is ~50k tokens,
// which is how a 12-turn run blew a 32k context and ended the gate mid-workflow.
//
// The refs in an OLD read are already dead: navigation clears the live ref set, so the agent is
// forbidden to actuate them. Reclaiming them is therefore free. The page TEXT is kept, because the
// agent may still need to reason about what it saw ("which listing did I pick?") -- this fix stops
// paying for dead references, it does not trim the trail.
func TestCompactSupersededReadPages(t *testing.T) {
	session := NewSession("s", "a", "n")
	session.AddUserMessage("find a listing")

	first := readPagePayload("https://www.example-target.test/en/", "SEARCH PAGE TEXT", 127)
	session.AddToolResult("c1", readPageToolName, first, false)
	compactSupersededReadPages(session, false) // only one read: must be untouched

	if got := session.Messages()[len(session.Messages())-1].Content; got != first {
		t.Fatal("the ONLY read is the live one: it must never be compacted")
	}

	second := readPagePayload("https://www.example-target.test/en/listings/detail/abc/", "DETAIL PAGE TEXT", 88)
	session.AddToolResult("c2", readPageToolName, second, false)
	compactSupersededReadPages(session, false)

	msgs := session.Messages()
	var older, newer string
	for _, m := range msgs {
		if m.Role != "tool" {
			continue
		}
		if m.ToolCallID == "c1" {
			older = m.Content
		}
		if m.ToolCallID == "c2" {
			newer = m.Content
		}
	}

	// The newest read is the LIVE ref set: touching it would destroy the agent's only actionable
	// vocabulary and break actuation outright.
	if newer != second {
		t.Error("the newest read must be left intact: its refs are the live, actionable set")
	}

	// The superseded read must have shed its dead refs...
	if strings.Contains(older, "\"elements\"") {
		t.Error("a superseded read must not keep its element records: those refs are already dead")
	}
	if !strings.Contains(older, "elements_omitted") {
		t.Error("the compacted read must SAY its elements were dropped, not silently lose them")
	}
	// ...and its stale TEXT with them. This assertion was inverted: it required the text to survive,
	// on the reasoning that "the agent may still need what it said". It is a page the agent has already
	// read and can re-read, it is 44-58% of the payload, and it is exactly as superseded as the refs
	// dropped beside it. Keeping it left stale narrative stacked in front of the live element list --
	// the only thing the agent can act on. Measured on a real recorded read: 16,984 -> 267 chars.
	if strings.Contains(older, "SEARCH PAGE TEXT") {
		t.Error("a superseded read must not keep its page text: it is stale narrative, and it is the bulk")
	}
	// The breadcrumb survives, so the agent can still say which page it saw and which listing it picked.
	if !strings.Contains(older, "https://www.example-target.test/en/") {
		t.Error("the superseded page's URL must survive as a breadcrumb")
	}

	// The whole point: it must actually be much smaller.
	if len(older) >= len(first)/2 {
		t.Errorf("compaction must reclaim the bulk of a stale read: %d -> %d bytes", len(first), len(older))
	}
	t.Logf("superseded read: %d -> %d bytes (%.0f%% reclaimed)",
		len(first), len(older), 100*(1-float64(len(older))/float64(len(first))))
}

// TestCompactSupersededReadPages_LeavesOtherToolsAlone: only read_page results supersede one
// another. A file read or a search result is not invalidated by navigation and must be untouched.
func TestCompactSupersededReadPages_LeavesOtherToolsAlone(t *testing.T) {
	session := NewSession("s", "a", "n")
	session.AddUserMessage("go")

	other := readPagePayload("https://example.com", "OTHER TOOL OUTPUT", 50)
	session.AddToolResult("x1", "some_other_tool", other, false)
	session.AddToolResult("r1", readPageToolName, readPagePayload("https://a", "A", 10), false)
	session.AddToolResult("r2", readPageToolName, readPagePayload("https://b", "B", 10), false)
	compactSupersededReadPages(session, false)

	for _, m := range session.Messages() {
		if m.ToolCallID == "x1" && m.Content != other {
			t.Error("a non-read_page tool result must never be compacted: nothing invalidated it")
		}
	}
}

// TestStripReadPageElements_RefusesWhatItCannotParse: an unparseable or already-compacted payload
// must be left alone rather than mangled.
func TestStripReadPageElements_RefusesWhatItCannotParse(t *testing.T) {
	rp := &agenttools.BrowserReadPageTool{}
	if _, ok := rp.CompactSuperseded("not json at all", nil, false); ok {
		t.Error("must refuse to rewrite a payload it cannot parse")
	}
	// Idempotent on the CURRENT compacted shape: no elements AND no text left to reclaim, so a
	// compaction pass running every turn must not thrash it.
	if _, ok := rp.CompactSuperseded(`{"result":{"value":{"url":"u","title":"t","elements_omitted":12,"note":"[superseded: ...]"}}}`, nil, false); ok {
		t.Error("an already-compacted read has nothing to reclaim; leave it be")
	}
	// The OLD compacted shape (text kept, elements dropped) still HAS prose to reclaim, so it is
	// correctly compacted again rather than treated as done -- a session carried across the change
	// converges instead of paying for the old shape forever.
	if _, ok := rp.CompactSuperseded(`{"result":{"value":{"url":"u","text":"stale prose","elements":[]}}}`, nil, false); !ok {
		t.Error("a read compacted under the old contract still carries prose; it must be reclaimed")
	}
}

// KOP-178: key-scoped supersession compacts only older results for the same path.
func TestCompactSupersededToolResults_PathScopedListDirectory(t *testing.T) {
	session := NewSession("s-list", "a", "n")
	session.AddUserMessage("inspect directories")

	session.AddAssistantMessage("", []llm.ToolCall{
		{ID: "call-a1", Type: "function", Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{"path":"dirA"}`}},
		{ID: "call-b1", Type: "function", Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{"path":"dirB"}`}},
	})
	session.AddToolResult("call-a1", "list_directory", "dirA old listing", false)
	session.AddToolResult("call-b1", "list_directory", "dirB listing", false)

	session.AddAssistantMessage("", []llm.ToolCall{
		{ID: "call-a2", Type: "function", Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{"path":"./dirA"}`}},
	})
	session.AddToolResult("call-a2", "list_directory", "dirA new listing", false)

	n := compactSupersededToolResults(session, "list_directory", &agenttools.ListDirectoryTool{}, false)
	if n != 1 {
		t.Fatalf("compacted = %d, want 1 (only dirA old listing)", n)
	}

	got := map[string]string{}
	for _, m := range session.Messages() {
		if m.Role == "tool" {
			got[m.ToolCallID] = m.Content
		}
	}
	if !strings.HasPrefix(got["call-a1"], "[superseded:") {
		t.Fatalf("call-a1 (same path) must be compacted; got %q", got["call-a1"])
	}
	if got["call-b1"] != "dirB listing" {
		t.Fatalf("call-b1 (different path) must stay intact; got %q", got["call-b1"])
	}
	if got["call-a2"] != "dirA new listing" {
		t.Fatalf("call-a2 (newest) must stay intact; got %q", got["call-a2"])
	}
}

func TestShouldCompactSupersededRead_PreservesKVCacheBelowPressureThreshold(t *testing.T) {
	session := NewSession("s-kv", "a", "n")
	session.AddUserMessage("check files")
	session.AddAssistantMessage("", []llm.ToolCall{
		{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "list_directory", Arguments: `{"path":"."}`}},
	})
	session.AddToolResult("c1", "list_directory", "small listing", false)

	// On a 32k context window, a tiny session is well below 60% pressure:
	// non-browser tools must not mutate earlier tool results in place.
	if shouldCompactSupersededRead(session, "list_directory", 32_768) {
		t.Fatalf("list_directory should not compact below 60%% context pressure (preserves KV cache)")
	}
	// browser_read_page must always compact to strip stale element refs.
	if !shouldCompactSupersededRead(session, readPageToolName, 32_768) {
		t.Fatalf("browser_read_page must always compact even below pressure threshold")
	}

	// Once the session crosses 60% of a small window, non-browser compaction activates.
	session.AddToolResult("c2", "list_directory", strings.Repeat("entry ", 400), false)
	if !shouldCompactSupersededRead(session, "list_directory", 500) {
		t.Fatalf("list_directory must compact once session exceeds 60%% of windowTokens")
	}
}
