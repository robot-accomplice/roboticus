package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// GetToolListTool lets the model actively query the full tool catalog on demand. The
// passively-injected catalog is token-capped and compacts out the long tail on a
// large tool set, so a tool the model needs can be invisible in the resident view;
// this returns the full (optionally query-filtered) name+description list so the model
// can discover it and then request_tools it by name. Additive to the passive catalog,
// not a replacement — the passive cue stays, this is the active escape for the tail.
type GetToolListTool struct{}

func (t *GetToolListTool) Name() string { return "get_tool_list" }
func (t *GetToolListTool) Description() string {
	return "List the tools available to load this turn (name + one-line description), optionally filtered by a search query. Use this to discover tools not currently on your surface, then request_tools to load the ones you need."
}
func (t *GetToolListTool) Risk() RiskLevel { return RiskSafe }
func (t *GetToolListTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Optional keyword to filter tools by name or description; omit to list all"}}}`)
}

func (t *GetToolListTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Query string `json:"query"`
	}
	_ = json.Unmarshal([]byte(params), &p)
	if tctx == nil || tctx.ListTools == nil {
		return &Result{Output: "Tool discovery is unavailable in this context."}, nil
	}
	query := strings.TrimSpace(p.Query)
	entries := tctx.ListTools(query)
	if len(entries) == 0 {
		if query != "" {
			return &Result{Output: fmt.Sprintf("No tools match %q. Try a broader query or omit it to list all tools.", query)}, nil
		}
		return &Result{Output: "No tools are available to list."}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Available tools (%d). Load the ones you need with request_tools:\n", len(entries))
	for _, e := range entries {
		fmt.Fprintf(&b, "- %s: %s\n", e.Name, e.Description)
	}
	return &Result{Output: b.String()}, nil
}
