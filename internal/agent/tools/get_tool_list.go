package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/security"
)

// GetToolListTool lets the model actively query the full tool catalog on demand. The
// passively-injected catalog is token-capped and compacts out the long tail on a
// large tool set, so a tool the model needs can be invisible in the resident view;
// with a query, the embedder ranks the catalog by meaning (never by words in the
// name); when it abstains, the full list is returned. The model then request_tools
// what it needs. Additive to the passive catalog,
// not a replacement — the passive cue stays, this is the active escape for the tail.
type GetToolListTool struct{}

func (t *GetToolListTool) Name() string { return "get_tool_list" }
func (t *GetToolListTool) Description() string {
	return "List the tools available to load this turn (name + one-line description). With a query, tools are ranked by relevance to what you describe. Use this to discover tools not currently on your surface, then request_tools to load the ones you need."
}
func (t *GetToolListTool) Risk() RiskLevel { return RiskSafe }
func (t *GetToolListTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Optional description of what you need (for example \"send a message to a person\"); omit to list all"}}}`)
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
	entries, ranked := tctx.ListTools(query)
	if len(entries) == 0 {
		return &Result{Output: "No tools are available to list."}, nil
	}
	var b strings.Builder
	if ranked {
		fmt.Fprintf(&b, "Tools ranked by relevance to %q (top %d). Call get_tool_list with no query for the full catalog. Load the ones you need with request_tools:\n", query, len(entries))
	} else if query != "" {
		fmt.Fprintf(&b, "Ranking is unavailable, so your query %q was not applied. This is the full catalog (%d); another query returns this same list. Choose from it and load the ones you need with request_tools:\n", query, len(entries))
	} else {
		fmt.Fprintf(&b, "Available tools (%d). Load the ones you need with request_tools:\n", len(entries))
	}
	for _, e := range entries {
		fmt.Fprintf(&b, "- %s: %s\n", e.Name, e.Description)
	}
	if !security.BashAvailable(!tctx.BashUnconfined) {
		b.WriteString("\nNote: bash is unavailable on this host because OS command confinement is not supported on this platform.\n")
	}
	return &Result{Output: b.String()}, nil
}
