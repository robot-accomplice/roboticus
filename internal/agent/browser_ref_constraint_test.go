package agent

import (
	"encoding/json"
	"testing"

	"roboticus/internal/llm"
)

// TestConstrainBrowserRefsToLiveSet encodes the shaping intent: with a live ref set, a browser
// actuation tool's `ref` becomes an enum of exactly those refs, `ref` is required, and `selector` is
// removed, so a fabricated ref ("submit_button") is unrepresentable to a schema-honoring decoder.
// Non-browser tools and the no-ref-set case are left untouched.
func TestConstrainBrowserRefsToLiveSet(t *testing.T) {
	clickParams := json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string","description":"old"},"selector":{"type":"string"}},"required":[]}`)
	fileParams := json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"selector":{"type":"string"},"files":{"type":"array"}},"required":["files"]}`)
	otherParams := json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)
	tools := []llm.ToolDef{
		{Function: llm.ToolFuncDef{Name: "browser_click", Parameters: clickParams}},
		{Function: llm.ToolFuncDef{Name: "browser_set_file_input", Parameters: fileParams}},
		{Function: llm.ToolFuncDef{Name: "web_search", Parameters: otherParams}},
	}
	constrainBrowserRefsToLiveSet(tools, []string{"e0", "e5", "e12"})

	// browser_click: ref -> enum, selector dropped, ref required.
	click := parseSchema(t, tools[0].Function.Parameters)
	props := click["properties"].(map[string]any)
	if _, hasSel := props["selector"]; hasSel {
		t.Error("selector must be dropped when a live ref set exists")
	}
	enum, ok := props["ref"].(map[string]any)["enum"].([]any)
	if !ok || len(enum) != 3 || enum[0] != "e0" || enum[2] != "e12" {
		t.Fatalf("ref enum = %v, want [e0 e5 e12]", props["ref"])
	}
	if !requiredHas(click["required"], "ref") {
		t.Error("ref must be required once selector is not a lever")
	}

	// browser_set_file_input: ref constrained AND its own required ("files") preserved.
	file := parseSchema(t, tools[1].Function.Parameters)
	if !requiredHas(file["required"], "ref") || !requiredHas(file["required"], "files") {
		t.Errorf("file input must require both ref and files, got %v", file["required"])
	}

	// non-browser tool untouched.
	if string(tools[2].Function.Parameters) != string(otherParams) {
		t.Error("non-browser tool must be left untouched")
	}
}

// TestConstrainBrowserRefsToLiveSet_NoRefsNoOp: with no read yet (no live refs), the tools are left
// untouched so a CSS selector remains the agent's only lever until it reads the page.
func TestConstrainBrowserRefsToLiveSet_NoRefsNoOp(t *testing.T) {
	clickParams := json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"selector":{"type":"string"}}}`)
	tools := []llm.ToolDef{{Function: llm.ToolFuncDef{Name: "browser_click", Parameters: clickParams}}}
	constrainBrowserRefsToLiveSet(tools, nil)
	if string(tools[0].Function.Parameters) != string(clickParams) {
		t.Error("with no live ref set the actuation tools must be untouched (selector stays the only lever)")
	}
}

func parseSchema(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("schema unmarshal: %v", err)
	}
	return m
}

func requiredHas(required any, key string) bool {
	arr, ok := required.([]any)
	if !ok {
		return false
	}
	for _, v := range arr {
		if s, ok := v.(string); ok && s == key {
			return true
		}
	}
	return false
}

// The rewrite count is the ONLY signal that the browser ref enum moved the prompt prefix: the
// tool count does not change, so the surface-mutation counter is blind to it. The count is
// trustworthy only if the rewrite is idempotent. If a second pass over the same ref set
// reported a change, every browser think pass would log a prefix break and the count would be
// noise in the latency readout rather than evidence.
func TestConstrainBrowserRefsToLiveSet_CountsOnlyRealChanges(t *testing.T) {
	params := func() json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string","description":"old"},"selector":{"type":"string"}},"required":[]}`)
	}
	tools := []llm.ToolDef{
		{Function: llm.ToolFuncDef{Name: "browser_click", Parameters: params()}},
		{Function: llm.ToolFuncDef{Name: "browser_type", Parameters: params()}},
		{Function: llm.ToolFuncDef{Name: "web_search", Parameters: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)}},
	}

	if n := constrainBrowserRefsToLiveSet(tools, []string{"e0", "e5"}); n != 2 {
		t.Fatalf("first pass rewrote %d tools, want the 2 browser actuation tools", n)
	}
	if n := constrainBrowserRefsToLiveSet(tools, []string{"e0", "e5"}); n != 0 {
		t.Fatalf("a repeat pass over the same ref set rewrote %d tools, want 0: the prefix did not move", n)
	}
	if n := constrainBrowserRefsToLiveSet(tools, []string{"e0", "e5", "e9"}); n != 2 {
		t.Fatalf("a new ref set rewrote %d tools, want 2: this is a real prefix break", n)
	}
	if n := constrainBrowserRefsToLiveSet(tools, nil); n != 0 {
		t.Fatalf("no live ref set must leave the schemas untouched; rewrote %d", n)
	}
}
