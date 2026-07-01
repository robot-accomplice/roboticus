package tools

import (
	"math"
	"testing"
)

// TestRankTools_SortsByAdjustedScore is the baseline ranking test.
// Two tools, one better matching the query; the better match must
// appear first in the ranked output.
func TestRankTools_SortsByAdjustedScore(t *testing.T) {
	tools := []*ToolDescriptor{
		{
			Name:        "web_search",
			Description: "Search the web",
			TokenCost:   50,
			Source:      ToolSourceBuiltIn,
			Embedding:   []float32{0.9, 0.1, 0.0},
		},
		{
			Name:        "memory_store",
			Description: "Store a memory",
			TokenCost:   30,
			Source:      ToolSourceBuiltIn,
			Embedding:   []float32{0.1, 0.9, 0.0},
		},
	}
	query := []float32{0.85, 0.15, 0.0}

	ranked := RankTools(tools, query, DefaultToolSearchConfig())
	if len(ranked) != 2 {
		t.Fatalf("want 2 ranked tools; got %d", len(ranked))
	}
	if ranked[0].Descriptor.Name != "web_search" {
		t.Fatalf("highest-similarity tool should rank first; got %q", ranked[0].Descriptor.Name)
	}
}

// TestRankTools_MCPPenaltyBreaksTies pins the v1.0.6 MCP latency
// semantic relevance only: a tool is ranked on how well it matches the task,
// not on its source. An MCP tool and a local tool with identical embeddings must
// score identically — penalizing MCP as a class was an arbitrary thumb on the
// scale, not a relevance signal.
func TestRankTools_ScoresMCPLikeAnyOtherTool(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "local_tool", Source: ToolSourceBuiltIn, Embedding: []float32{0.9, 0.1}, TokenCost: 50},
		{Name: "remote_tool", Source: ToolSourceMCP, MCPServer: "someserver", Embedding: []float32{0.9, 0.1}, TokenCost: 50},
	}
	query := []float32{0.9, 0.1}

	ranked := RankTools(tools, query, DefaultToolSearchConfig())
	byName := map[string]RankedTool{}
	for _, r := range ranked {
		byName[r.Descriptor.Name] = r
	}

	if math.Abs(byName["remote_tool"].AdjustedScore-byName["local_tool"].AdjustedScore) > 1e-9 {
		t.Fatalf("MCP and local tools with identical embeddings must score equally; local=%v remote=%v",
			byName["local_tool"].AdjustedScore, byName["remote_tool"].AdjustedScore)
	}
	// Adjusted score is the raw cosine — no source-based penalty.
	if math.Abs(byName["remote_tool"].AdjustedScore-byName["remote_tool"].RawScore) > 1e-9 {
		t.Fatalf("adjusted score must equal raw cosine (no MCP penalty); raw=%v adjusted=%v",
			byName["remote_tool"].RawScore, byName["remote_tool"].AdjustedScore)
	}
}

// TestRankTools_NoEmbeddingsScoresZero guards the graceful-degradation
// case: tools without cached embeddings still appear in the ranked
// output (so always-include pinning can pick them up), but score 0.0
// so any embedded tool ranks above them.
func TestRankTools_NoEmbeddingsScoresZero(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "no_embedding", Source: ToolSourceBuiltIn, TokenCost: 50},
	}
	ranked := RankTools(tools, []float32{0.9, 0.1}, DefaultToolSearchConfig())
	if len(ranked) != 1 {
		t.Fatalf("want 1 ranked tool; got %d", len(ranked))
	}
	if ranked[0].AdjustedScore != 0 {
		t.Fatalf("tool without embedding should score 0; got %v", ranked[0].AdjustedScore)
	}
}

// TestSearchAndPrune_PinsAlwaysInclude is the v1.0.6 Rust-parity
// contract: tools in AlwaysInclude MUST appear in the output even
// if they'd rank below the TopK cutoff on semantic score alone.
// Matches Rust's top_k_with_pinned.
func TestSearchAndPrune_PinsAlwaysInclude(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "irrelevant_a", Source: ToolSourceBuiltIn, Embedding: []float32{0.9, 0.1}, TokenCost: 50},
		{Name: "irrelevant_b", Source: ToolSourceBuiltIn, Embedding: []float32{0.9, 0.1}, TokenCost: 50},
		{Name: "memory_store", Source: ToolSourceBuiltIn, Embedding: []float32{0.0, 0.0}, TokenCost: 30},
	}
	query := []float32{0.9, 0.1}

	cfg := DefaultToolSearchConfig()
	cfg.TopK = 2 // pinning would otherwise be pushed out
	cfg.AlwaysInclude = []string{"memory_store"}

	selected, stats := SearchAndPrune(tools, query, cfg)
	names := extractNames(selected)
	if !containsName(names, "memory_store") {
		t.Fatalf("memory_store must be pinned; got selection %v", names)
	}
	if stats.CandidatesConsidered != 3 {
		t.Fatalf("stats should count all 3 candidates considered; got %d", stats.CandidatesConsidered)
	}
}

// TestSearchAndPrune_BudgetEnforcement pins the token-budget contract:
// pinned tools consume budget first, then the top-scoring rest fill
// until either TopK or TokenBudget is reached.
func TestSearchAndPrune_BudgetEnforcement(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "cheap", Source: ToolSourceBuiltIn, Embedding: []float32{0.9, 0.1}, TokenCost: 10},
		{Name: "medium", Source: ToolSourceBuiltIn, Embedding: []float32{0.8, 0.2}, TokenCost: 50},
		{Name: "expensive", Source: ToolSourceBuiltIn, Embedding: []float32{0.7, 0.3}, TokenCost: 500},
	}
	query := []float32{0.9, 0.1}

	cfg := DefaultToolSearchConfig()
	cfg.TopK = 10
	cfg.TokenBudget = 100 // fits cheap + medium, NOT expensive
	cfg.AlwaysInclude = nil

	selected, _ := SearchAndPrune(tools, query, cfg)
	names := extractNames(selected)
	if containsName(names, "expensive") {
		t.Fatalf("budget should have excluded 'expensive' (cost 500 > remaining %d); got %v", cfg.TokenBudget, names)
	}
	if !containsName(names, "cheap") || !containsName(names, "medium") {
		t.Fatalf("both 'cheap' and 'medium' should fit; got %v", names)
	}
}

// TestSearchAndPrune_StatsReportCorrectly confirms the telemetry
// surface matches Rust's ToolSearchStats. Operators reading trace
// annotations rely on these numbers being accurate.
func TestSearchAndPrune_StatsReportCorrectly(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "kept", Source: ToolSourceBuiltIn, Embedding: []float32{0.9, 0.1}, TokenCost: 50},
		{Name: "pruned_1", Source: ToolSourceBuiltIn, Embedding: []float32{0.1, 0.9}, TokenCost: 50},
		{Name: "pruned_2", Source: ToolSourceBuiltIn, Embedding: []float32{0.0, 1.0}, TokenCost: 50},
	}
	query := []float32{0.9, 0.1}

	cfg := DefaultToolSearchConfig()
	cfg.TopK = 1
	cfg.TokenBudget = 10_000
	cfg.AlwaysInclude = nil

	_, stats := SearchAndPrune(tools, query, cfg)
	if stats.CandidatesConsidered != 3 {
		t.Fatalf("considered = %d; want 3", stats.CandidatesConsidered)
	}
	if stats.CandidatesSelected != 1 {
		t.Fatalf("selected = %d; want 1", stats.CandidatesSelected)
	}
	if stats.CandidatesPruned != 2 {
		t.Fatalf("pruned = %d; want 2", stats.CandidatesPruned)
	}
	if stats.TokenSavings != 100 {
		t.Fatalf("token savings = %d; want 100 (50+50 pruned)", stats.TokenSavings)
	}
	if stats.EmbeddingStatus != "ok" {
		t.Fatalf("status = %q; want 'ok'", stats.EmbeddingStatus)
	}
}

// TestSearchAndPrune_ReportsNoQueryEmbeddingStatus is the graceful-
// degradation signal: when the orchestrator couldn't produce a query
// embedding (embedding provider down, empty query, etc.), stats
// should flag "no_query_embedding" so operators can diagnose why
// tool selection looks uniformly zero-scored.
func TestSearchAndPrune_ReportsNoQueryEmbeddingStatus(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "a", Source: ToolSourceBuiltIn, Embedding: []float32{0.9, 0.1}, TokenCost: 50},
	}
	// Empty query embedding.
	_, stats := SearchAndPrune(tools, nil, DefaultToolSearchConfig())
	if stats.EmbeddingStatus != "no_query_embedding" {
		t.Fatalf("status = %q; want 'no_query_embedding' when query embedding is empty", stats.EmbeddingStatus)
	}
}

func TestSearchAndPrune_PreservesDescriptorOrderOnEqualScores(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "alpha", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "beta", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "gamma", Source: ToolSourceBuiltIn, TokenCost: 10},
	}

	cfg := DefaultToolSearchConfig()
	cfg.TopK = 3
	cfg.TokenBudget = 100
	cfg.AlwaysInclude = nil

	selected, _ := SearchAndPrune(tools, nil, cfg)
	names := extractNames(selected)
	want := []string{"alpha", "beta", "gamma"}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("selection[%d] = %q, want %q", i, names[i], want[i])
		}
	}
}

// TestDefaultToolSearchConfig_MatchesRustParity freezes the Rust-
// parity defaults. If a future edit changes these, it should be a
// deliberate choice that breaks the test, not an accidental drift.
//
// The ranking knobs (TopK/TokenBudget) mirror Rust's
// SearchConfig::default in crates/roboticus-agent/src/tool_search.rs.
//
// AlwaysInclude is deliberately NOT Rust's SearchConfig::default value
// (`["memory_store", "delegate"]`) — that Rust default is an agent-crate
// test fixture, not the runtime pin list. Rust's runtime owner
// (crates/roboticus-pipeline/src/core/tool_prune.rs) overrides it with
// `always_include_operational_tools()` — a 12-item list of subagent,
// task-lifecycle, skill-management, and memory-write tools. Go now restores
// seven more of those operational inventory surfaces directly:
// `list-subagent-roster`, `list-available-skills`, `compose-skill`,
// `compose-subagent`, `orchestrate-subagents`, `task-status`, and
// `list-open-tasks`, and the first-class `obsidian_write` vault authoring
// tool. The remaining missing families stay
// tracked separately under the other System 02 roadmap items.
//
// Go's AlwaysInclude is the functional analogue: memory-recall
// primitives that Go refined beyond the Rust baseline (per System 03
// SYS-03-005 — `recall_memory` with richer lookup and `search_memories`
// are recorded as Go improvements), plus the two Rust-parity
// introspection tools, plus `get_subagent_status`, `list-subagent-roster`,
// `list-available-skills`, `compose-skill`, `compose-subagent`,
// `orchestrate-subagents`, `task-status`, `list-open-tasks`, and
// `obsidian_write`. The list
// pins only names that are
// actually registered, so
// every pin is guaranteed to survive ranking — there are no silent no-op pins.
// TestDefaultToolSearchConfig_LeanBase pins the responsiveness trim (operator directive,
// shaping-over-guards): the default surface is a LEAN 3-tool base, NOT the old Rust-parity
// 9-cap / 5-pin that shipped ~20-30K tokens of tool schemas every turn (the proven
// cross-box latency anchor). The base is the minimal always-present set; the model pulls
// more via request_tools/get_tool_list on demand. This is a deliberate divergence from the
// Rust SearchConfig default. tool_search.top_k is TOML-tunable for an opportunistic head.
func TestDefaultToolSearchConfig_LeanBase(t *testing.T) {
	cfg := DefaultToolSearchConfig()
	if cfg.TopK != 3 {
		t.Fatalf("TopK = %d; want 3 (lean base, base-only by default)", cfg.TopK)
	}
	if cfg.TokenBudget != 4000 {
		t.Fatalf("TokenBudget = %d; want 4000", cfg.TokenBudget)
	}
	wantIncludes := map[string]bool{
		"request_tools": true, // escape hatch: pull any catalog tool on demand
		"recall_memory": true, // memory access
		"get_tool_list": true, // discovery: search the full catalog, then pull
	}
	if len(cfg.AlwaysInclude) != len(wantIncludes) {
		t.Fatalf("AlwaysInclude = %v; want %d entries: %v", cfg.AlwaysInclude, len(wantIncludes), wantIncludes)
	}
	for _, name := range cfg.AlwaysInclude {
		if !wantIncludes[name] {
			t.Fatalf("AlwaysInclude contains unexpected %q; want one of %v", name, wantIncludes)
		}
	}
}

// The pinned base must be emitted in FIXED AlwaysInclude order regardless of per-query
// scores, so the tool-block prefix stays byte-stable and llama.cpp prefix-caches it
// (Neufreund measured ~23x: warm ~91ms vs a full re-eval). Ranking the base per query
// would reshuffle the prefix every turn and defeat the cache.
func TestSearchAndPrune_PinnedBaseEmittedInFixedAlwaysIncludeOrder(t *testing.T) {
	// alpha embeds orthogonal to the query (low score); bravo embeds parallel (high score).
	// By SCORE bravo would come first; AlwaysInclude declares [alpha, bravo], so alpha must.
	tools := []*ToolDescriptor{
		{Name: "alpha", Source: ToolSourceBuiltIn, TokenCost: 10, Embedding: []float32{0, 1}},
		{Name: "bravo", Source: ToolSourceBuiltIn, TokenCost: 10, Embedding: []float32{1, 0}},
		{Name: "charlie", Source: ToolSourceBuiltIn, TokenCost: 10, Embedding: []float32{0.5, 0.5}},
	}
	cfg := DefaultToolSearchConfig()
	cfg.TopK = 3
	cfg.AlwaysInclude = []string{"alpha", "bravo"}
	selected, _ := SearchAndPrune(tools, []float32{1, 0}, cfg)
	if len(selected) < 2 {
		t.Fatalf("expected >=2 selected, got %d", len(selected))
	}
	if selected[0].Descriptor.Name != "alpha" || selected[1].Descriptor.Name != "bravo" {
		t.Fatalf("pinned base must follow AlwaysInclude order [alpha, bravo] (cache-stable prefix), not score order; got [%s, %s]",
			selected[0].Descriptor.Name, selected[1].Descriptor.Name)
	}
}

func TestSearchAndPrune_PreservesCapabilityDiscoveryPinsWithoutEmbeddings(t *testing.T) {
	tools := []*ToolDescriptor{
		{Name: "irrelevant", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "recall_memory", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "search_memories", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "get_memory_stats", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "get_runtime_context", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "get_subagent_status", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "introspect", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "list-subagent-roster", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "list-available-skills", Source: ToolSourceBuiltIn, TokenCost: 10},
		{Name: "compose-skill", Source: ToolSourceBuiltIn, TokenCost: 10},
	}

	cfg := DefaultToolSearchConfig()
	cfg.TopK = 3
	cfg.TokenBudget = 30
	cfg.AlwaysInclude = []string{"introspect", "list-available-skills", "compose-skill"}

	selected, stats := SearchAndPrune(tools, nil, cfg)
	names := extractNames(selected)
	for _, want := range cfg.AlwaysInclude {
		if !containsName(names, want) {
			t.Fatalf("capability-discovery pin %q dropped with no query embedding; selected=%v", want, names)
		}
	}
	if stats.EmbeddingStatus != "no_query_embedding" {
		t.Fatalf("embedding status = %q, want no_query_embedding", stats.EmbeddingStatus)
	}
}

// TestCosineSimilarity_EdgeCases pins degenerate-input behavior:
// mismatched lengths, zero vectors, identical vectors, opposite
// vectors. Ranking correctness depends on all of these being
// predictable.
func TestCosineSimilarity_EdgeCases(t *testing.T) {
	cases := []struct {
		name    string
		a, b    []float32
		wantMin float64
		wantMax float64
	}{
		{"empty", []float32{}, []float32{}, 0, 0},
		{"mismatched length", []float32{1, 0}, []float32{1, 0, 0}, 0, 0},
		{"zero vector a", []float32{0, 0}, []float32{1, 0}, 0, 0},
		{"zero vector b", []float32{1, 0}, []float32{0, 0}, 0, 0},
		{"identical unit", []float32{1, 0, 0}, []float32{1, 0, 0}, 1, 1},
		{"opposite unit", []float32{1, 0, 0}, []float32{-1, 0, 0}, -1, -1},
		{"orthogonal", []float32{1, 0, 0}, []float32{0, 1, 0}, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cosineSimilarity(tc.a, tc.b)
			if got < tc.wantMin-1e-9 || got > tc.wantMax+1e-9 {
				t.Fatalf("cosine(%v, %v) = %v; want in [%v, %v]", tc.a, tc.b, got, tc.wantMin, tc.wantMax)
			}
		})
	}
}

// TestSearchAndPruneWithCatalog_HeadAndCatalogSplit pins the TopK-based split
// contract: the native band = always-include floor + top query-ranked tools up
// to config.TopK; the catalog band = every remaining ranked tool as a thin
// name+description row. The split is at the same boundary as SearchAndPrune,
// so the two bands are disjoint and together cover all input tools.
func TestSearchAndPruneWithCatalog_HeadAndCatalogSplit(t *testing.T) {
	// 1 pinned + 8 scored tools. Query = {1,0}; embeddings give strictly
	// decreasing cosine so ranking is deterministic.
	tools := []*ToolDescriptor{
		{Name: "pinned_tool", Description: "desc of pinned_tool", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{0.5, 0.5}},
		{Name: "tool_a", Description: "desc of tool_a", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{1.0, 0.0}},
		{Name: "tool_b", Description: "desc of tool_b", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{0.9, 0.1}},
		{Name: "tool_c", Description: "desc of tool_c", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{0.8, 0.2}},
		{Name: "tool_d", Description: "desc of tool_d", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{0.7, 0.3}},
		{Name: "tool_e", Description: "desc of tool_e", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{0.6, 0.4}},
		{Name: "tool_f", Description: "desc of tool_f", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{0.5, 0.5}},
		{Name: "tool_g", Description: "desc of tool_g", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{0.4, 0.6}},
		{Name: "tool_h", Description: "desc of tool_h", Source: ToolSourceBuiltIn, TokenCost: 50, Embedding: []float32{0.3, 0.7}},
	}
	query := []float32{1.0, 0.0}

	// TopK=3: native = 1 pinned + top 2 ranked (tool_a, tool_b). Catalog = remaining 6.
	cfg := ToolSearchConfig{
		TopK:          3,
		TokenBudget:   100_000, // large: budget never cuts
		AlwaysInclude: []string{"pinned_tool"},
	}

	native, catalog := SearchAndPruneWithCatalog(tools, query, cfg)

	// Native must equal SearchAndPrune with the same config (same names, same order).
	wantNative, _ := SearchAndPrune(tools, query, cfg)
	if len(native) != len(wantNative) {
		t.Fatalf("native band len = %d; want %d (same as SearchAndPrune)", len(native), len(wantNative))
	}
	for i := range wantNative {
		if native[i].Descriptor.Name != wantNative[i].Descriptor.Name {
			t.Fatalf("native[%d] = %q; want %q", i, native[i].Descriptor.Name, wantNative[i].Descriptor.Name)
		}
	}

	// Native has exactly TopK=3 tools (1 pinned + top 2 ranked).
	if len(native) != 3 {
		t.Fatalf("native band len = %d; want 3 (TopK=3: 1 pinned + 2 ranked)", len(native))
	}

	nativeNames := make(map[string]struct{}, len(native))
	for _, r := range native {
		nativeNames[r.Descriptor.Name] = struct{}{}
	}
	if _, ok := nativeNames["pinned_tool"]; !ok {
		t.Fatal("pinned_tool must be in native band")
	}
	// The two highest-scored non-pinned tools (tool_a, tool_b) must be in native.
	for _, name := range []string{"tool_a", "tool_b"} {
		if _, ok := nativeNames[name]; !ok {
			t.Fatalf("%q must be in native band (top-2 ranked)", name)
		}
	}

	// Catalog band: remaining 6 tools, non-overlapping with native.
	wantCatalog := len(tools) - 3
	if len(catalog) != wantCatalog {
		t.Fatalf("catalog band len = %d; want %d", len(catalog), wantCatalog)
	}
	for _, e := range catalog {
		if e.Name == "" {
			t.Fatal("catalog entry has empty Name")
		}
		if e.Description == "" {
			t.Fatalf("catalog entry %q has empty Description", e.Name)
		}
		if _, ok := nativeNames[e.Name]; ok {
			t.Fatalf("catalog entry %q also appears in native band (overlap)", e.Name)
		}
	}

	// Together they cover all tools.
	if len(native)+len(catalog) != len(tools) {
		t.Fatalf("native(%d)+catalog(%d) != tools(%d)", len(native), len(catalog), len(tools))
	}
}

// Helpers for tests.

func extractNames(ranked []RankedTool) []string {
	names := make([]string, len(ranked))
	for i, r := range ranked {
		names[i] = r.Descriptor.Name
	}
	return names
}

func containsName(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
