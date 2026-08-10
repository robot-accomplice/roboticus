package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// estimateForTest mirrors the chars/4 schema estimate used by the real preamble
// accounting, so the budget math in these tests matches production behavior.
func estimateForTest(t llm.ToolDef) int {
	return (len(t.Function.Name) + len(t.Function.Description) + len(t.Function.Parameters) + 3) / 4
}

func toolDef(name string, schemaChars int) llm.ToolDef {
	return llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{
		Name:       name,
		Parameters: json.RawMessage(`{"d":"` + strings.Repeat("x", schemaChars) + `"}`),
	}}
}

func names(defs []llm.ToolDef) map[string]bool {
	m := make(map[string]bool, len(defs))
	for _, d := range defs {
		m[d.Function.Name] = true
	}
	return m
}

// When hydration causes the overflow, the tool the model JUST hydrated is appended
// at the tail of the set; evicting it would break a multi-step plan (request_tools(B)
// -> B evicted before use). So eviction is tail-first among non-floor: the
// most-recently-added survive, earlier (embedding-ranked, re-hydratable) tools go
// first. (Adversary review of the backstop, thrust-1 ABORT continuation.)
func TestBoundToolDefsToBudget_ProtectsMostRecentlyHydrated(t *testing.T) {
	floor := map[string]struct{}{"request_tools": {}}
	fl := toolDef("request_tools", 40)
	oldNative := toolDef("old_native", 4000)       // earlier in the set (embedding-ranked front)
	justHydrated := toolDef("just_hydrated", 4000) // appended last (the model just requested it)
	defs := []llm.ToolDef{fl, oldNative, justHydrated}
	// Budget fits the floor + exactly ONE non-floor tool.
	budget := estimateForTest(fl) + estimateForTest(oldNative) + estimateForTest(justHydrated)/2
	kept, _ := boundToolDefsToBudget(defs, floor, budget, estimateForTest)
	km := names(kept)
	if !km["request_tools"] || !km["just_hydrated"] || km["old_native"] {
		t.Fatalf("must keep floor + the most-recently-hydrated (tail) and evict the earlier tool; kept=%v", km)
	}
}

// fudgeSchemaEstimate adds a ~15% margin over the chars/4 estimate to cover the chat
// template's per-tool JSON wrapping, so the backstop's overflow guarantee survives
// template overhead on small-ctx hosts (Adversary review of the backstop).
func TestFudgeSchemaEstimate(t *testing.T) {
	if got := fudgeSchemaEstimate(1000); got != 1150 {
		t.Fatalf("fudgeSchemaEstimate(1000) = %d, want 1150 (~15%% margin)", got)
	}
	if got := fudgeSchemaEstimate(0); got != 0 {
		t.Fatalf("fudgeSchemaEstimate(0) = %d, want 0", got)
	}
}

// toolPreambleBudget is the reviewable tuning knob: how much of the input budget the
// hydrated tool schemas may claim before eviction. It reserves what the system prompt
// and memory already consumed, PLUS a fixed share for the bounded catalog and a
// minimum conversation/overlay floor, so tools can never consume the whole budget and
// (with the catalog + history reserved) the assembled prompt cannot overflow n_ctx. It
// floors at zero: on a host too small even for the reserves, tools collapse to the
// mandatory floor rather than going negative.
func TestToolPreambleBudget(t *testing.T) {
	// budget 12288 (0.75 x 16384), sys 2000, mem 3072 (residentMemoryCap on this budget):
	// reserve = budget/4 = 3072; tools get 12288 - 2000 - 3072 - 3072 = 4144.
	if got := toolPreambleBudget(12288, 2000, 3072, 0); got != 4144 {
		t.Fatalf("toolPreambleBudget(12288,2000,3072,0) = %d, want 4144", got)
	}
	// A modest turn (small sys+mem) leaves a generous tool allotment (no over-eviction
	// on the common case).
	if got := toolPreambleBudget(12288, 800, 500, 0); got <= 6000 {
		t.Fatalf("a light turn must leave a generous tool budget; got %d", got)
	}
	// Never negative: a tiny host whose reserves exceed the budget yields 0, so the
	// backstop collapses tools to the inviolable floor rather than computing nonsense.
	if got := toolPreambleBudget(1000, 800, 400, 0); got != 0 {
		t.Fatalf("toolPreambleBudget must floor at 0 when reserves exceed budget; got %d", got)
	}
	// A trailing overlay is preamble the turn did not choose, so it comes out of the TOOL
	// allotment, never out of the conversation floor. Omitting this term is what let turn
	// 3c28a7a0 keep every tool while the overlay ate the reserve: same budget as the first
	// case, minus a 3044-token brief.
	if got := toolPreambleBudget(12288, 2000, 3072, 3044); got != 1100 {
		t.Fatalf("toolPreambleBudget must charge the overlay to tools, not to history; got %d, want 1100", got)
	}
}

// The backstop's load-bearing guarantee: bound the tool-schema preamble so it can
// never exceed the budget (the context-window-overflow prevention), while the
// mandatory floor is inviolable (matching ensureFloorPresent — a starved surface
// that drops request_tools/recall_memory is unrecoverable). Under budget is a no-op.
func TestBoundToolDefsToBudget(t *testing.T) {
	floor := map[string]struct{}{"request_tools": {}, "recall_memory": {}}

	// 1. Under budget: no-op, nothing evicted.
	small := []llm.ToolDef{toolDef("a", 40), toolDef("b", 40)}
	kept, evicted := boundToolDefsToBudget(small, floor, 1_000_000, estimateForTest)
	if evicted != 0 || len(kept) != len(small) {
		t.Fatalf("under budget must be a no-op; got kept=%d evicted=%d", len(kept), evicted)
	}

	// 2. Over budget: the kept schemas fit the budget, and the count is accurate.
	big := []llm.ToolDef{
		toolDef("request_tools", 40),
		toolDef("recall_memory", 40),
		toolDef("t1", 4000), toolDef("t2", 4000), toolDef("t3", 4000), toolDef("t4", 4000),
	}
	budget := 2000
	kept, evicted = boundToolDefsToBudget(big, floor, budget, estimateForTest)
	total := 0
	for _, d := range kept {
		total += estimateForTest(d)
	}
	if total > budget {
		t.Fatalf("kept schemas (%d tok) must fit the budget (%d)", total, budget)
	}
	if evicted != len(big)-len(kept) {
		t.Fatalf("evicted count %d != %d-%d", evicted, len(big), len(kept))
	}
	if evicted == 0 {
		t.Fatalf("an over-budget set must evict something")
	}
	// Floor is inviolable even when it means staying present.
	km := names(kept)
	if !km["request_tools"] || !km["recall_memory"] {
		t.Fatalf("floor tools must never be evicted; kept=%v", km)
	}

	// 3. Floor alone exceeds the budget: floor is STILL fully kept (inviolable),
	// all non-floor evicted. A too-tight budget cannot drop the recovery floor.
	fatFloor := []llm.ToolDef{toolDef("request_tools", 8000), toolDef("recall_memory", 8000), toolDef("t1", 4000)}
	kept, _ = boundToolDefsToBudget(fatFloor, floor, 1000, estimateForTest)
	km = names(kept)
	if !km["request_tools"] || !km["recall_memory"] {
		t.Fatalf("floor must survive even when it alone exceeds budget; kept=%v", km)
	}
	if km["t1"] {
		t.Fatalf("non-floor must be evicted when the budget is exhausted by the floor")
	}
}
