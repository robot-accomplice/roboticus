package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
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

// suggestCatalogNames returns up to max real catalog names most similar to the unknown guesses,
// ranked by how many of the guess's tokens appear in each entry's name+description. It reuses
// tokenizeForRanking (shared with the tool/workflow search) so "web-interaction-method" resolves
// to web/http tools rather than an unrelated file tool. Returns nil when nothing overlaps, so the
// caller falls back to get_tool_list rather than fabricating a suggestion.
func suggestCatalogNames(tctx *Context, unknown []string, max int) []string {
	if tctx == nil || tctx.ListTools == nil {
		return nil
	}
	all := tctx.ListTools("")
	if len(all) == 0 {
		return nil
	}
	want := map[string]struct{}{}
	for _, u := range unknown {
		for _, tok := range tokenizeForRanking(strings.ToLower(u)) {
			want[tok] = struct{}{}
		}
	}
	if len(want) == 0 {
		return nil
	}
	type scored struct {
		name  string
		score int
	}
	ranked := make([]scored, 0, len(all))
	for _, e := range all {
		hay := strings.ToLower(e.Name + " " + e.Description)
		score := 0
		for tok := range want {
			if strings.Contains(hay, tok) {
				score++
			}
		}
		if score > 0 {
			ranked = append(ranked, scored{e.Name, score})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
	out := make([]string, 0, max)
	for _, r := range ranked {
		out = append(out, r.name)
		if len(out) >= max {
			break
		}
	}
	return out
}
