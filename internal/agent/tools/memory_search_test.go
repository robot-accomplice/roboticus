package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"roboticus/testutil"
)

func TestRenderMemoryResults_LegibleAndDeTiered(t *testing.T) {
	results := []memResult{
		{SourceTable: "semantic_memory", SourceID: "s1", Content: "preferences seat_pref: 14C", Category: "preferences"},
		{SourceTable: "knowledge_facts", SourceID: "k1", Content: "mentor is Venkataraman", Category: "graph"},
	}
	out := renderMemoryResults("seat", results)

	// Value is present as plain text (not raw JSON).
	if !strings.Contains(out, "seat_pref: 14C") || !strings.Contains(out, "Venkataraman") {
		t.Fatalf("expected values in plain text, got: %q", out)
	}
	// No tier/table label leaks to the model.
	for _, tier := range []string{"semantic_memory", "knowledge_facts", "source_table", "source_id"} {
		if strings.Contains(out, tier) {
			t.Fatalf("tier/structure leaked into model-facing output: found %q in %q", tier, out)
		}
	}
	// Each row exposes a recall id for the pull-by-id escape hatch.
	if !strings.Contains(out, "s1") || !strings.Contains(out, "k1") {
		t.Fatalf("expected pull-by-id ids in output, got: %q", out)
	}
}

// Regression: renderMemoryResults truncated the preview with a raw byte slice.
// LIKE-fallback tiers (relationship_memory, procedural_memory, knowledge_facts)
// are NOT pre-truncated by truncateRunesSafe (only the FTS leg is), so a cut at
// memoryPreviewCap could land mid-rune and emit invalid UTF-8 into model-facing
// output. WHY it matters: the model must never be handed a corrupted replacement
// char in place of a real character. The content is built from multi-byte runes
// with one straddling the cap so a raw byte slice would split it.
func TestRenderMemoryResults_LIKEFallbackPreviewIsValidUTF8(t *testing.T) {
	// "x" + 200×"世" (3 bytes each) = 601 bytes; byte index memoryPreviewCap
	// (300) falls inside a rune, so a raw preview[:300] would be invalid UTF-8.
	content := "x" + strings.Repeat("世", 200)
	if len(content) <= memoryPreviewCap || utf8.RuneStart(content[memoryPreviewCap]) {
		t.Fatalf("test setup: byte %d must be mid-rune to exercise the split", memoryPreviewCap)
	}
	// relationship_memory is a LIKE-fallback tier — its content reaches
	// renderMemoryResults without any prior rune-safe truncation.
	results := []memResult{{SourceTable: "relationship_memory", SourceID: "rel-1", Content: content}}

	out := renderMemoryResults("世", results)

	if !utf8.ValidString(out) {
		t.Fatalf("rendered output is not valid UTF-8 — preview cut split a multi-byte rune")
	}
	if !strings.Contains(out, "...") {
		t.Fatalf("expected truncated preview to end with ellipsis, got: %q", out)
	}
}

// Answer-fidelity regression (v1.3.10 soak RCA): the populated recall Output
// must carry values ONLY — no narration header, no imperative preamble. A weak
// model reflects tool-result imperatives back as its user-facing answer, so
// "Found N memories matching Q" and "Answer directly ... call recall_memory"
// echoed verbatim replaced the real answer and dropped the load-bearing fact.
// This asserts the scaffolding is gone; the values/ids stay (covered above).
func TestRenderMemoryResults_NoReflectableScaffolding(t *testing.T) {
	results := []memResult{
		{SourceTable: "semantic_memory", SourceID: "s1", Content: "preferences seat_pref: 14C", Category: "preferences"},
	}
	out := strings.ToLower(renderMemoryResults("seat", results))

	// The exact phrases the weak model parroted, plus the narration header.
	for _, scaffold := range []string{
		"answer directly",
		"call recall_memory",
		"found 1 memories",
		"memories matching",
		"if you need more detail",
	} {
		if strings.Contains(out, scaffold) {
			t.Fatalf("reflectable scaffolding leaked into recall Output: found %q in %q", scaffold, out)
		}
	}
}

func TestRecallFactEnvelope_CarriesTierMachineOnly(t *testing.T) {
	results := []memResult{
		{SourceTable: "semantic_memory", SourceID: "s1", Content: "preferences seat_pref: 14C", Category: "preferences"},
	}
	raw := buildMemoryFactEnvelope(results)
	var env memoryFactEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("envelope not valid JSON: %v", err)
	}
	if len(env.Facts) != 1 || env.Facts[0].Source != "semantic_memory" || env.Facts[0].Value == "" {
		t.Fatalf("expected one tier-tagged fact, got %+v", env.Facts)
	}
}

// Regression: search_memories tool must exist and return results from FTS + LIKE.
// Before fix: no search_memories tool existed; model had no way to find topic-specific memories.

func TestRecallMemory_TopicNoStore(t *testing.T) {
	tool := NewMemoryRecallTool(nil)
	result, err := tool.Execute(context.Background(), `{"query": "example"}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if result.Output != "memory store not available" {
		t.Errorf("output = %q", result.Output)
	}
}

func TestRecallMemory_NoIDOrQueryReturnsGuidance(t *testing.T) {
	store := testutil.TempStore(t)
	tool := NewMemoryRecallTool(store)
	result, err := tool.Execute(context.Background(), `{"query": ""}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !strings.Contains(strings.ToLower(result.Output), "memory_id or a query") {
		t.Errorf("output = %q", result.Output)
	}
}

func TestRecallMemory_TopicFTSFindsEpisodicMemory(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed episodic memory — FTS trigger should auto-populate memory_fts.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES ('ep-example-1', 'project', 'Example USD stablecoin discussion with team', 5, 'active')`)

	tool := NewMemoryRecallTool(store)
	result, err := tool.Execute(ctx, `{"query": "example"}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if strings.Contains(result.Output, "No memories found") {
		t.Errorf("should find example memory via FTS, got: %s", result.Output)
	}
	if !strings.Contains(result.Output, "Example USD") {
		t.Errorf("result should contain Example USD content, got: %s", result.Output)
	}
}

func TestRecallMemory_TopicLIKEFallbackFindsRelationship(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed relationship memory (not in FTS — uses LIKE fallback).
	_, _ = store.ExecContext(ctx,
		`INSERT INTO relationship_memory (id, entity_id, entity_name, trust_score, interaction_summary, interaction_count)
		 VALUES ('rel-1', 'example-corp', 'Example Corporation', 0.7, 'Ongoing contract negotiation', 5)`)

	tool := NewMemoryRecallTool(store)
	result, err := tool.Execute(ctx, `{"query": "Example"}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if strings.Contains(result.Output, "No memories found") {
		t.Errorf("should find Example Corporation via LIKE, got: %s", result.Output)
	}
	if !strings.Contains(result.Output, "Example Corporation") {
		t.Errorf("result should contain entity name, got: %s", result.Output)
	}
}

func TestRecallMemory_TopicFindsKnowledgeFacts(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, _ = store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence)
		 VALUES ('fact-ledger', 'Billing Service', 'depends_on', 'Ledger Service', 0.8)`)

	tool := NewMemoryRecallTool(store)
	result, err := tool.Execute(ctx, `{"query": "Ledger"}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if strings.Contains(result.Output, "No memories found") {
		t.Fatalf("should find graph fact, got: %s", result.Output)
	}
	if !strings.Contains(result.Output, "Billing Service depends_on Ledger Service") {
		t.Fatalf("expected graph fact in recall results, got: %s", result.Output)
	}
}

// TestRecallMemory_TopicNoResults pins the empty-recall answer-fidelity contract
// (sibling of the v1.3.10 populated-branch RCA). The empty-recall Output must be a
// minimal, non-imperative signal — a weak model that reflects tool output verbatim
// must never be handed steering prose to echo, whose worst case here was literally
// emitting "do not tell the user that a memory lookup failed". The steering that
// used to live in this per-result Output is now persistent, every-turn steering in
// the tool Description; assert it moved rather than vanished.
func TestRecallMemory_TopicNoResults(t *testing.T) {
	store := testutil.TempStore(t)
	tool := NewMemoryRecallTool(store)
	result, err := tool.Execute(context.Background(), `{"query": "zzzznonexistent"}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	// The Output is the minimal signal and nothing else.
	if result.Output != EmptyRecallSignal {
		t.Fatalf("empty recall Output must be the minimal signal %q, got: %q", EmptyRecallSignal, result.Output)
	}
	// No reflectable directive prose may leak into the model-facing Output.
	for _, imperative := range []string{"do not", "answer from", "lookup failed", "was not stored", "internal lookup"} {
		if strings.Contains(strings.ToLower(result.Output), imperative) {
			t.Fatalf("empty recall Output must carry no reflectable steering; found %q in %q", imperative, result.Output)
		}
	}
	// The steering now lives in the persistent tool Description.
	desc := strings.ToLower(tool.Description())
	if !strings.Contains(desc, "no matches") || !strings.Contains(desc, "current conversation") {
		t.Fatalf("empty-recall steering must live in the recall_memory Description, got: %q", tool.Description())
	}
}

func TestRecallMemory_TopicConfidenceReinforce(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed episodic memory + index entry at confidence 0.5.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES ('ep-test', 'test', 'Example project timeline review', 5, 'active')`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, confidence)
		 VALUES ('idx-ep-test', 'episodic_memory', 'ep-test', 'Example project timeline', 0.5)`)

	tool := NewMemoryRecallTool(store)
	_, _ = tool.Execute(ctx, `{"query": "example"}`, nil)

	// Check confidence was reinforced by +0.1 (not reset to 1.0).
	var conf float64
	row := store.QueryRowContext(ctx, `SELECT confidence FROM memory_index WHERE id = 'idx-ep-test'`)
	if err := row.Scan(&conf); err != nil {
		t.Fatalf("scan confidence: %v", err)
	}
	if conf < 0.59 || conf > 0.61 {
		t.Errorf("confidence should be ~0.6 (was 0.5, +0.1), got %f", conf)
	}
}

// Regression: BuildMemoryIndex must accept an optional query for query-aware selection.
// Before fix: index was static — same 20 entries regardless of what user asked about.

func TestBuildMemoryIndex_QueryAware(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed a Example-related index entry at moderate confidence.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-example', 'project', 'Example USD', 'Example USD project details and timeline', 0.7, 'active')`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES ('idx-example', 'semantic_memory', 'sem-example', 'Example USD project details and timeline', 'project', 0.7)`)

	// Seed a higher-confidence unrelated entry.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-other', 'general', 'unrelated', 'Unrelated high confidence entry', 0.95, 'active')`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES ('idx-other', 'semantic_memory', 'sem-other', 'Unrelated high confidence entry', 'general', 0.95)`)

	// Without query: Example might not be in top results (lower confidence).
	noQuery := BuildMemoryIndex(ctx, store, 2)
	// With query: Example should be in results.
	withQuery := BuildMemoryIndex(ctx, store, 2, "example")

	if !strings.Contains(withQuery, "Example USD") {
		t.Errorf("query-aware index should contain Example entry, got: %s", withQuery)
	}
	// The no-query path should still work.
	if noQuery == "" {
		t.Error("no-query index should not be empty")
	}
}

func TestBuildMemoryIndex_ToolNoiseFiltered(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed tool-output noise entries.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES ('idx-noise1', 'episodic', 'ep-1', 'bash: Thu Apr 9 22:36:42', '', 1.0)`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES ('idx-noise2', 'episodic', 'ep-2', 'get_runtime_context: Agent: default', '', 1.0)`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES ('idx-noise3', 'episodic', 'ep-3', 'search_files: no matches found', '', 1.0)`)

	// Seed one real entry.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-1', 'programming', 'go-concurrency', 'Go concurrency patterns', 0.8, 'active')`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES ('idx-real', 'semantic_memory', 'sem-1', 'Go concurrency patterns', 'programming', 0.8)`)

	result := BuildMemoryIndex(ctx, store, 20)
	if strings.Contains(result, "bash:") {
		t.Error("index should filter tool noise: bash output")
	}
	if strings.Contains(result, "get_runtime_context:") {
		t.Error("index should filter tool noise: runtime context")
	}
	if strings.Contains(result, "search_files: no matches") {
		t.Error("index should filter tool noise: empty search")
	}
	if !strings.Contains(result, "Go concurrency") {
		t.Error("index should include real memory entries")
	}
}

func TestBuildMemoryIndex_IncludesSearchInstruction(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-1', 'test', 'test-entry', 'Test entry', 0.8, 'active')`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES ('idx-1', 'semantic_memory', 'sem-1', 'Test entry', '', 0.8)`)

	result := BuildMemoryIndex(ctx, store, 20)
	if strings.Contains(result, "search_memories") {
		t.Error("index must not mention the retired search_memories tool")
	}
	if !strings.Contains(result, "recall_memory") {
		t.Error("index should mention recall_memory tool")
	}
}

// Regression: recall_memory confidence reinforce must use +0.1, not reset to 1.0.
// Before fix: confidence = 1.0 on every recall, causing all entries to pile up at max.

func TestMemoryRecallTool_ConfidenceIncrementalReinforce(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed episodic memory + index entry at confidence 0.5.
	_, _ = store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance)
		 VALUES ('ep-1', 'test', 'Test content', 5)`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, confidence)
		 VALUES ('idx-ep-1', 'episodic_memory', 'ep-1', 'Test', 0.5)`)

	tool := NewMemoryRecallTool(store)
	_, _ = tool.Execute(ctx, `{"memory_id": "ep-1", "source_table": "episodic_memory"}`, nil)

	var conf float64
	row := store.QueryRowContext(ctx, `SELECT confidence FROM memory_index WHERE source_table = 'episodic_memory' AND source_id = 'ep-1'`)
	if err := row.Scan(&conf); err != nil {
		t.Fatalf("scan: %v", err)
	}
	// Should be 0.6 (+0.1), NOT 1.0.
	if conf > 0.61 {
		t.Errorf("confidence should be 0.6 (incremental +0.1), got %f — regression: was resetting to 1.0", conf)
	}
	if conf < 0.59 {
		t.Errorf("confidence should be at least 0.6, got %f", conf)
	}
}

func TestBuildMemoryIndex_NoTierLabelsNoSearchMemories(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	_, _ = store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES ('sem-seat', 'preferences', 'seat preference', '14C', 0.8, 'active')`)
	_, _ = store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES ('idx-seat', 'semantic_memory', 'sem-seat', 'seat preference 14C', 'preferences', 0.8)`)

	idx := BuildMemoryIndex(ctx, store, 20)
	if idx == "" {
		t.Fatalf("expected an index")
	}
	if strings.Contains(idx, "semantic_memory") {
		t.Fatalf("tier label leaked into index: %q", idx)
	}
	if strings.Contains(idx, "search_memories") {
		t.Fatalf("retired tool named in index footer: %q", idx)
	}
	if !strings.Contains(idx, "recall_memory") {
		t.Fatalf("footer should reference recall_memory")
	}
}
