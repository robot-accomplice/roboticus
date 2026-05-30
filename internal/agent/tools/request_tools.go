package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// RequestToolsTool lets the model pull catalog tools into the live tool surface
// on demand. The catalog (names + one-line descriptions) is resident every turn;
// full schemas are hydrated here so the next ReAct iteration can call them
// natively. This realizes the catalog -> on-demand fetch pattern for tools.
type RequestToolsTool struct{}

func (t *RequestToolsTool) Name() string { return "request_tools" }
func (t *RequestToolsTool) Description() string {
	return "Load tools listed in the tool catalog so you can call them. Pass the exact catalog names in `names`; their full definitions become available on your next step."
}
func (t *RequestToolsTool) Risk() RiskLevel { return RiskSafe }
func (t *RequestToolsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"names":{"type":"array","items":{"type":"string"},"description":"Exact catalog tool names to load"}},"required":["names"]}`)
}

func (t *RequestToolsTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	var p struct {
		Names []string `json:"names"`
	}
	_ = json.Unmarshal([]byte(params), &p)
	if len(p.Names) == 0 {
		return &Result{Output: "No tool names provided. Pass the exact catalog names in `names`."}, nil
	}
	if tctx == nil || tctx.RequestTools == nil {
		return &Result{Output: "Tool hydration is unavailable in this context."}, nil
	}
	loaded, unknown := tctx.RequestTools(p.Names)
	var b strings.Builder
	if len(loaded) > 0 {
		fmt.Fprintf(&b, "Loaded: %s. Call them directly now.", strings.Join(loaded, ", "))
	}
	if len(unknown) > 0 {
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		fmt.Fprintf(&b, "Not in the catalog: %s. Check the tool catalog for exact names.", strings.Join(unknown, ", "))
	}
	return &Result{Output: b.String()}, nil
}
