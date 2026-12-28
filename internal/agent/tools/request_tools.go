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

// RequestToolsName is the name RequestToolsTool registers under.
const RequestToolsName = "request_tools"

// RequestedToolNames returns the tool names a request_tools call asked to load.
// It is the one parser of the tool's argument format, so callers that read
// recorded calls (the cross-turn carry-over) cannot drift from Execute.
func RequestedToolNames(params string) []string {
	var p struct {
		Names []string `json:"names"`
	}
	_ = json.Unmarshal([]byte(params), &p)
	return p.Names
}

func (t *RequestToolsTool) Name() string { return RequestToolsName }
func (t *RequestToolsTool) Description() string {
	return "Load tools listed in the tool catalog so you can call them. Pass the exact catalog names in `names`; their full definitions become available on your next step."
}
func (t *RequestToolsTool) Risk() RiskLevel { return RiskSafe }
func (t *RequestToolsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"names":{"type":"array","items":{"type":"string"},"description":"Exact catalog tool names to load"}},"required":["names"]}`)
}

func (t *RequestToolsTool) Execute(_ context.Context, params string, tctx *Context) (*Result, error) {
	names := RequestedToolNames(params)
	if len(names) == 0 {
		return &Result{Output: "No tool names provided. Pass the exact catalog names in `names`."}, nil
	}
	if tctx == nil || tctx.RequestTools == nil {
		return &Result{Output: "Tool hydration is unavailable in this context."}, nil
	}
	loaded, unknown := tctx.RequestTools(names)
	if len(loaded) > 0 {
		cohesion := make([]string, 0, 8)
		cohesion = append(cohesion, BrowserCohesionSet(loaded)...)
		cohesion = append(cohesion, WorkspaceReadCohesionSet(loaded)...)
		if len(cohesion) > 0 {
			extraLoaded, _ := tctx.RequestTools(cohesion)
			loaded = append(loaded, extraLoaded...)
		}
	}
	var b strings.Builder
	if len(loaded) > 0 {
		// Factual tool-surface status, NOT an imperative: an earlier imperative
		// ("Call them directly now.") was parroted back to the user as an answer. The
		// loop now forces a think iteration (with a continuation instruction) after a
		// bare hydration so the model calls these on its own; this string only reports
		// what became available. A model can still parrot any string, but that residual
		// is bounded by MaxTurns/deadline, not shipped structurally as it was before.
		fmt.Fprintf(&b, "Hydrated onto your tool surface: %s.", strings.Join(loaded, ", "))
	}
	if len(unknown) > 0 {
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		fmt.Fprintf(&b, "Not in the catalog: %s.", strings.Join(unknown, ", "))
		// Hand the model the closest REAL names inline so a wrong guess self-corrects on its next
		// step instead of looping into another slow round-trip. RCA'd from the KOP-93 (#326) baseline-primary
		// soak: the model guessed non-existent names, got a bare rejection, and re-guessed -- a
		// tool-discovery churn that on a slow local model blows the turn's liveness budget.
		if sug := suggestCatalogNames(tctx, unknown, 5); len(sug) > 0 {
			fmt.Fprintf(&b, " Did you mean: %s? Load the exact name with request_tools, or call get_tool_list for the full catalog.", strings.Join(sug, ", "))
		} else {
			b.WriteString(" Call get_tool_list to see the exact catalog names.")
		}
	}
	return &Result{Output: b.String()}, nil
}

// suggestCatalogNames returns up to max real catalog names nearest in meaning to the unknown
// guesses, from the embedder-ranked catalog hook. It returns nil when the embedder abstains, so
// the caller points the model at get_tool_list rather than offering names chosen by shared words.
func suggestCatalogNames(tctx *Context, unknown []string, maxLen int) []string {
	if tctx == nil || tctx.ListTools == nil {
		return nil
	}
	entries, ranked := tctx.ListTools(strings.Join(unknown, " "))
	if !ranked {
		return nil
	}
	out := make([]string, 0, maxLen)
	for _, e := range entries {
		out = append(out, e.Name)
		if len(out) >= maxLen {
			break
		}
	}
	return out
}
