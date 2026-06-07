# Memory recall as a single verb — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Collapse `recall_memory` + `search_memories` into one polymorphic, tier-blind retrieval verb, with facts routed through `Result.Metadata` so the model-facing output can be fully de-tiered and legible.

**Architecture:** `recall_memory(memory_id?, query?)` resolves an id to full content or a topic to a ranked list of legible, de-tiered previews (the FTS `content` is already value-shaped per tier). A shared `searchMemories` + `renderMemoryResults` back both the id-miss fallback and the (retired) search path. Facts for the verifier/index travel via `Result.Metadata`, not the output string. `search_memories` is removed across all internal sites; the injected memory index drops its `[tier]` labels.

**Tech Stack:** Go, SQLite (FTS5), the in-repo agent/pipeline. Tests use the existing `*_test.go` harness in `internal/agent/tools` and `internal/pipeline`.

**Design spec:** `docs/plans/2026-06-05-memory-recall-single-verb-design.md`

**Branch:** `c/v1.1.0-program` (stay; do not cut a feature branch).

---

## File Structure

- **`internal/agent/tools/memory_search.go`** (NEW) — owns the shared retrieval internals: the `memResult` type, `searchMemories(ctx, store, query, limit)`, `renderMemoryResults([]memResult)` (legible, de-tiered), and `buildMemoryFactEnvelope([]memResult)` / `recallFactEnvelope(...)`. No tool type. Keeps `memory_recall.go` under the line cap.
- **`internal/agent/tools/memory_recall.go`** (MODIFY) — `MemoryRecallTool` only. Polymorphic `Execute`, de-tiered output + `Result.Metadata` facts, de-tiered `BuildMemoryIndex`. `MemorySearchTool` removed.
- **`internal/pipeline/tool_facts.go`** (MODIFY) — harvest facts from `Result.Metadata`; delete `harvestSearchMemories`.
- **`internal/agent/loop.go`** (MODIFY) — re-point the arg-backfill normalizer and the proactive-action synthesizer to `recall_memory`.
- **`internal/pipeline/guards_truthfulness.go`**, **`internal/agent/prompt.go`**, **`internal/pipeline/pipeline_run_stages.go`**, **`internal/agent/tools/{registry,tool_search,semantics}.go`**, **`internal/core/{config,config_defaults}.go`**, **`internal/daemon/{daemon,benchmark_runtime,daemon_adapters}.go`**, **`internal/llm/exercise.go`** (MODIFY) — retire the `search_memories` name.

---

## Task 1: Shared retrieval internals (`memory_search.go`)

**Files:**
- Create: `internal/agent/tools/memory_search.go`
- Modify: `internal/agent/tools/memory_recall.go` (remove the search SQL from `MemorySearchTool.Execute`, which is deleted in Task 4)
- Test: `internal/agent/tools/memory_search_test.go` (exists)

- [ ] **Step 1: Write the failing test for the legible, de-tiered renderer**

Add to `internal/agent/tools/memory_search_test.go`:

```go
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
```

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./internal/agent/tools/ -run TestRenderMemoryResults_LegibleAndDeTiered -v`
Expected: FAIL — `undefined: renderMemoryResults` (and `memResult` if not yet moved).

- [ ] **Step 3: Create `memory_search.go` with the moved search core + renderer**

Create `internal/agent/tools/memory_search.go`. Move `memResult` and the FTS+LIKE search body verbatim from the current `MemorySearchTool.Execute` (`memory_recall.go:205-366`) into `searchMemories`, returning `[]memResult` (no rendering). Add the renderer + fact envelope:

```go
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// memResult is one retrieved memory candidate. SourceTable/Category are internal
// (used to shape Content upstream and to record machine-only facts); they are
// never rendered into model-facing output.
type memResult struct {
	SourceTable string `json:"source_table"`
	SourceID    string `json:"source_id"`
	Content     string `json:"content"`
	Category    string `json:"category,omitempty"`
}

const memoryPreviewCap = 300 // ceiling for a single preview line

// searchMemories runs the FTS5 + LIKE retrieval used by recall-by-topic. It is
// the single search implementation; recall_memory's id-miss fallback and its
// empty-args path both call it. limit<=0 || limit>25 is normalized to 10.
func searchMemories(ctx context.Context, store *db.Store, query string, limit int) []memResult {
	if store == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	if limit <= 0 || limit > 25 {
		limit = 10
	}
	// --- BEGIN: body moved verbatim from MemorySearchTool.Execute (the two
	// legs: FTS5 MATCH on memory_fts, then LIKE fallback across tiers), ending
	// at the `results` slice, plus the confidence-reinforce loop. Drop the
	// json.MarshalIndent/Result wrapping AND the zero-results early return
	// (renderMemoryResults owns that now). In the moved body, rename the old
	// `args.Query` -> `query` and `args.Limit` -> `limit` (args no longer
	// exists here). ---
	// (paste the existing leg-1 + leg-2 SQL here, building `results []memResult`)
	// --- END moved body ---
	return results
}

// renderMemoryResults turns candidates into a legible, de-tiered, ranked list.
// The FTS triggers already store value-shaped content per tier
// (semantic -> "category key: value", knowledge_facts -> "subject relation
// object", ...), so no per-tier switch is needed: render Content as a line.
func renderMemoryResults(query string, results []memResult) string {
	if len(results) == 0 {
		return fmt.Sprintf("No stored memories matched %q (internal lookup only). "+
			"Answer from the current conversation and provided context; do not tell "+
			"the user that a memory lookup failed or that the topic wasn't stored.", query)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Found %d memories matching %q. Answer directly from the values below; "+
		"call recall_memory with the listed id only if you need more detail than shown:\n", len(results), query)
	for i, r := range results {
		preview := strings.TrimSpace(r.Content)
		if len(preview) > memoryPreviewCap {
			preview = preview[:memoryPreviewCap] + "..."
		}
		fmt.Fprintf(&b, "%d. %s (recall id: %s)\n", i+1, preview, r.SourceID)
	}
	return strings.TrimRight(b.String(), "\n")
}
```

> Note: `searchMemories` already reinforces confidence on matched entries in the
> current code (the `UPDATE memory_index ... confidence` loop at
> `memory_recall.go:354-359`). Keep that loop inside `searchMemories`.

- [ ] **Step 4: Run the renderer test to verify it passes**

Run: `go test ./internal/agent/tools/ -run TestRenderMemoryResults_LegibleAndDeTiered -v`
Expected: PASS.

- [ ] **Step 5: Add and run the fact-envelope test**

```go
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
```

Add to `memory_search.go`:

```go
// memoryFactEnvelope is the machine-only fact side-channel carried in
// Result.Metadata. Distinct shape so existing metadata consumers
// (ParseInspectionProof / ParseArtifactProof / ReplayFingerprintForResult)
// return not-ok on it.
type memoryFactEnvelope struct {
	Facts []memoryFact `json:"memory_facts"`
}

type memoryFact struct {
	Subject string `json:"subject"`
	Value   string `json:"value"`
	Source  string `json:"source"` // internal tier — machine-only, never shown to the model
}

func buildMemoryFactEnvelope(results []memResult) json.RawMessage {
	if len(results) == 0 {
		return nil
	}
	env := memoryFactEnvelope{}
	for _, r := range results {
		subj := r.Category
		if subj == "" {
			subj = r.SourceTable
		}
		env.Facts = append(env.Facts, memoryFact{Subject: subj, Value: r.Content, Source: r.SourceTable})
		if len(env.Facts) >= 5 {
			break
		}
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}
```

Run: `go test ./internal/agent/tools/ -run TestRecallFactEnvelope_CarriesTierMachineOnly -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add internal/agent/tools/memory_search.go internal/agent/tools/memory_search_test.go
git commit -m "feat(memory): shared searchMemories + de-tiered renderMemoryResults + fact envelope"
```

---

## Task 2: Polymorphic `recall_memory`

**Files:**
- Modify: `internal/agent/tools/memory_recall.go:29-147` (Description, ParameterSchema, Execute)
- Test: `internal/agent/tools/memory_recall_test.go` (exists)

- [ ] **Step 1: Write failing tests for the four resolution paths**

```go
func TestRecallMemory_TopicReturnsLegiblePreviewAndMetadata(t *testing.T) {
	store := newTestStore(t) // existing helper in this package's tests
	seedSemantic(t, store, "preferences", "seat_pref", "14C")
	tool := NewMemoryRecallTool(store)

	res, err := tool.Execute(context.Background(), `{"query":"seat"}`, nil)
	if err != nil { t.Fatal(err) }
	if !strings.Contains(res.Output, "14C") { t.Fatalf("value missing from output: %q", res.Output) }
	if strings.Contains(res.Output, "semantic_memory") { t.Fatalf("tier leaked: %q", res.Output) }
	if len(res.Metadata) == 0 { t.Fatalf("expected fact metadata side-channel") }
}

func TestRecallMemory_BadIdWithTopicFallsBack(t *testing.T) {
	store := newTestStore(t)
	seedSemantic(t, store, "preferences", "seat_pref", "14C")
	tool := NewMemoryRecallTool(store)
	res, err := tool.Execute(context.Background(), `{"memory_id":"nope","query":"seat"}`, nil)
	if err != nil { t.Fatal(err) }
	if !strings.Contains(res.Output, "14C") { t.Fatalf("fallback search did not find value: %q", res.Output) }
}

func TestRecallMemory_BadIdNoTopicReturnsRetryGuidance(t *testing.T) {
	store := newTestStore(t)
	tool := NewMemoryRecallTool(store)
	res, err := tool.Execute(context.Background(), `{"memory_id":"nope"}`, nil)
	if err != nil { t.Fatal(err) }
	if !strings.Contains(strings.ToLower(res.Output), "topic") { t.Fatalf("expected retry-with-topic guidance: %q", res.Output) }
}

func TestRecallMemory_SchemaHasNoSourceTable(t *testing.T) {
	tool := NewMemoryRecallTool(nil)
	if strings.Contains(string(tool.ParameterSchema()), "source_table") {
		t.Fatalf("source_table must not appear in the recall schema")
	}
}
```

> If `newTestStore`/`seedSemantic` helpers do not already exist in
> `memory_recall_test.go` / `memory_search_test.go`, add minimal ones that open
> an in-memory `db.Store` (see existing tests in `internal/db` and
> `internal/agent/tools` for the pattern) and insert a `semantic_memory` row
> (the FTS trigger auto-populates `memory_fts`).

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./internal/agent/tools/ -run TestRecallMemory_ -v`
Expected: FAIL — `query` unrecognized / schema still has `source_table`.

- [ ] **Step 3: Rewrite Description, ParameterSchema, and Execute**

Replace `memory_recall.go:30-50`:

```go
func (t *MemoryRecallTool) Description() string {
	return "Recall from memory by id or by topic. Pass memory_id to fetch a known entry in full, " +
		"or query with a topic/keyword to get a ranked list of matching memories you can answer from " +
		"directly (each lists a recall id for fetching more detail). If you have neither, just call it " +
		"with the topic of the user's question."
}
func (t *MemoryRecallTool) Risk() RiskLevel { return RiskSafe }
func (t *MemoryRecallTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"memory_id": { "type": "string", "description": "The id of a specific memory to fetch in full (from a memory index or a prior recall result)." },
			"query": { "type": "string", "description": "Topic, keyword, or phrase to recall by when you don't have a specific id (e.g. 'seat preference', 'deployment window')." },
			"limit": { "type": "integer", "description": "Max results for a topic recall (default 10, max 25)." }
		}
	}`)
}
```

Replace the body of `Execute` (`memory_recall.go:52-147`) with the polymorphic resolver. Keep the existing id-resolution helper code (index lookup + table scan + `scanToMap` + confidence reinforce) for the id path; route misses/topics to `searchMemories`:

```go
func (t *MemoryRecallTool) Execute(ctx context.Context, argsJSON string, tctx *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "memory store not available"}, nil
	}
	var args struct {
		MemoryID string `json:"memory_id"`
		Query    string `json:"query"`
		Limit    int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return &Result{Output: "invalid arguments: " + err.Error()}, nil
	}

	// 1. Precise id wins.
	if strings.TrimSpace(args.MemoryID) != "" {
		if out, ok := t.recallByID(ctx, args.MemoryID); ok {
			return out, nil
		}
		// 2. id miss: fall back to topic search if we have one.
		if strings.TrimSpace(args.Query) == "" {
			return &Result{Output: "No memory entry with id '" + args.MemoryID +
				"'. Recall by topic instead: call recall_memory with a query describing what you need.",
				Source: "builtin"}, nil
		}
	}

	// 3. Topic recall (also the path for id-miss-with-query).
	if strings.TrimSpace(args.Query) == "" {
		return &Result{Output: "Provide a memory_id or a query topic to recall.", Source: "builtin"}, nil
	}
	results := searchMemories(ctx, t.store, args.Query, args.Limit)
	return &Result{
		Output:   renderMemoryResults(args.Query, results),
		Metadata: buildMemoryFactEnvelope(results),
		Source:   "builtin",
	}, nil
}
```

Extract the existing id-resolution + reinforce code (current `memory_recall.go:68-147`) into a method that returns de-tiered full content and the fact envelope:

```go
// recallByID resolves a single entry to full, de-tiered content. ok=false means
// the id did not resolve (caller falls back to topic search).
func (t *MemoryRecallTool) recallByID(ctx context.Context, id string) (*Result, bool) {
	// (reuse existing index->table resolution + scanToMap + confidence reinforce)
	// Build `content map[string]any` for the resolved row, then:
	//   - capture sourceTable locally for the fact envelope (machine-only);
	//   - DELETE the "source_table" key from `content` before rendering so the
	//     model-facing Output carries no tier label;
	//   - Output = the de-tiered JSON/legible content; Metadata =
	//     buildMemoryFactEnvelope([]memResult{{SourceTable: sourceTable,
	//     SourceID: id, Content: <key: value or subject relation object>,
	//     Category: <category>}}).
	// Return (&Result{...}, true) on hit; (nil, false) on miss.
}
```

> Detail for `recallByID`: in the current code the resolved `content` map sets
> `content["source_table"] = sourceTable` at `:98-99` and `:132`. Remove those
> two assignments from the **model-facing** map (de-tier), but pass `sourceTable`
> into `buildMemoryFactEnvelope` so the harvester still gets the tier
> machine-only. For the fact `Content`, use `key: value` for semantic_memory and
> `subject relation object` for knowledge_facts (mirrors the FTS content shape).

- [ ] **Step 4: Run the recall tests to verify they pass**

Run: `go test ./internal/agent/tools/ -run TestRecallMemory_ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools/memory_recall.go internal/agent/tools/memory_recall_test.go
git commit -m "feat(memory): recall_memory becomes polymorphic (id or topic), de-tiered output + fact metadata"
```

---

## Task 3: Empty-args query backfill

**Files:**
- Modify: `internal/agent/loop.go:2665-2690` (`normalizeMemorySearchArgsFromSession`) and its dispatch caller
- Test: `internal/agent/loop_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestRecallMemory_EmptyArgsBackfillsQueryFromLastUser(t *testing.T) {
	session := newTestSession(t) // existing helper
	session.AddUserMessage("what is my seat preference?")
	out, changed := normalizeMemoryRecallArgsFromSession("recall_memory", `{}`, session)
	if !changed { t.Fatalf("expected backfill to fire") }
	if !strings.Contains(out, "seat preference") { t.Fatalf("query not backfilled: %q", out) }
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/agent/ -run TestRecallMemory_EmptyArgsBackfillsQueryFromLastUser -v`
Expected: FAIL — `undefined: normalizeMemoryRecallArgsFromSession`.

- [ ] **Step 3: Re-point and rename the normalizer**

In `loop.go:2665`, rename `normalizeMemorySearchArgsFromSession` → `normalizeMemoryRecallArgsFromSession` and change the guard. New trigger: tool is `recall_memory`, and there is no usable `query` **and** no `memory_id`:

```go
func normalizeMemoryRecallArgsFromSession(toolName, args string, session *Session) (string, bool) {
	if strings.TrimSpace(strings.ToLower(toolName)) != "recall_memory" || session == nil {
		return args, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &fields); err != nil {
		return args, false
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "query")) != "" {
		return args, false
	}
	if strings.TrimSpace(cronJSONFieldString(fields, "memory_id")) != "" {
		return args, false // a precise id needs no topic backfill
	}
	query := lastUserContent(session)
	if strings.TrimSpace(query) == "" {
		return args, false
	}
	encoded, err := json.Marshal(query)
	if err != nil {
		return args, false
	}
	fields["query"] = encoded
	encodedArgs, err := json.Marshal(fields)
	if err != nil {
		return args, false
	}
	return string(encodedArgs), true
}
```

Update the single dispatch caller (grep `normalizeMemorySearchArgsFromSession` — there is one call site alongside `normalizeCronCreateArgsFromSession`) to the new name.

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/agent/ -run TestRecallMemory_EmptyArgsBackfillsQueryFromLastUser -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/loop.go internal/agent/loop_test.go
git commit -m "feat(memory): backfill recall_memory query from last user message when given no id/query"
```

---

## Task 4: Remove the `MemorySearchTool` type and its registration

**Files:**
- Modify: `internal/agent/tools/memory_recall.go` (delete `MemorySearchTool`, `NewMemorySearchTool`, and the old `Execute` search body — now lives in `searchMemories`)
- Modify: `internal/daemon/daemon.go:386`, `internal/daemon/benchmark_runtime.go:281`

- [ ] **Step 1: Delete the tool type**

Remove from `memory_recall.go`: the `MemorySearchTool` struct, `NewMemorySearchTool`, and its `Name/Description/Risk/ParameterSchema/Execute` (the SQL body already moved to `searchMemories` in Task 1). Leave `BuildMemoryIndex` and helpers in place (Task 9 edits them).

- [ ] **Step 2: Remove the registration lines**

Delete `tools.Register(agenttools.NewMemorySearchTool(store))` at `daemon.go:386` and `benchmark_runtime.go:281`.

- [ ] **Step 3: Build to verify no references remain to the type**

Run: `go build ./...`
Expected: PASS (if it fails, it names a remaining caller — fix it in the relevant later task).

- [ ] **Step 4: Commit**

```bash
git add internal/agent/tools/memory_recall.go internal/daemon/daemon.go internal/daemon/benchmark_runtime.go
git commit -m "refactor(memory): remove MemorySearchTool; search lives in shared searchMemories"
```

---

## Task 5: Retire the `search_memories` name in registries/lists

**Files:**
- Modify: `internal/agent/tools/registry.go:219`, `internal/agent/tools/tool_search.go:161`, `internal/core/config_defaults.go:320`, `internal/agent/tools/semantics.go:98`, `internal/daemon/daemon_adapters.go:271`, `internal/core/config.go:99` (comment)
- Test: `internal/agent/tools/registry_test.go`

- [ ] **Step 1: Write the failing assertion test**

```go
func TestMemoryRecallFloor_NoSearchMemories(t *testing.T) {
	for _, n := range MemoryRecallFloor() {
		if n == "search_memories" {
			t.Fatalf("search_memories must be retired from the recall floor")
		}
	}
	found := false
	for _, n := range MemoryRecallFloor() {
		if n == "recall_memory" { found = true }
	}
	if !found { t.Fatalf("recall_memory must remain in the floor") }
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/agent/tools/ -run TestMemoryRecallFloor_NoSearchMemories -v`
Expected: FAIL.

- [ ] **Step 3: Remove the name from each list**

- `registry.go:219`: `var memoryRecallFloor = []string{"recall_memory", "get_memory_stats"}`
- `tool_search.go:161`: delete the `"search_memories",` line from `AlwaysInclude`.
- `config_defaults.go:320`: delete the `"search_memories",` line from `AlwaysInclude`.
- `semantics.go:98`: change the case to `case "recall_memory", "get_memory_stats", "query_knowledge_graph", "find_workflow":`.
- `daemon_adapters.go:271`: change to `"recall_memory", "get_memory_stats", "get_runtime_context", "get_subagent_status",`.
- `config.go:99`: update the comment so it no longer cites `search_memories` as an included name.

- [ ] **Step 4: Run to verify it passes + build**

Run: `go test ./internal/agent/tools/ -run TestMemoryRecallFloor_NoSearchMemories -v && go build ./...`
Expected: PASS / build OK.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools/registry.go internal/agent/tools/tool_search.go internal/core/config_defaults.go internal/agent/tools/semantics.go internal/daemon/daemon_adapters.go internal/core/config.go
git commit -m "refactor(memory): drop search_memories from floors, always-include, and semantics"
```

---

## Task 6: Harvest facts from `Result.Metadata`

**Files:**
- Modify: `internal/pipeline/tool_facts.go` (`ExtractToolFacts`, `harvestToolResult`, `harvestRecallMemory`; delete `harvestSearchMemories`)
- Test: `internal/pipeline/tool_facts_test.go` (or the existing facts test file)

- [ ] **Step 1: Write the failing test**

```go
func TestHarvestRecallMemory_ReadsMetadataEnvelope(t *testing.T) {
	meta := []byte(`{"memory_facts":[{"subject":"seat_pref","value":"14C","source":"semantic_memory"}]}`)
	facts := harvestRecallMemory("Found 1 memories... (recall id: s1)", meta)
	if len(facts) != 1 || facts[0].Subject != "seat_pref" || facts[0].Value != "14C" {
		t.Fatalf("expected fact from metadata, got %+v", facts)
	}
}

func TestHarvestRecallMemory_NoMetadataHarvestsNothing(t *testing.T) {
	if facts := harvestRecallMemory("some legible text", nil); len(facts) != 0 {
		t.Fatalf("expected no facts without metadata, got %+v", facts)
	}
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/pipeline/ -run TestHarvestRecallMemory_ -v`
Expected: FAIL — `harvestRecallMemory` signature takes one arg / parses body.

- [ ] **Step 3: Switch harvesting to metadata**

In `tool_facts.go`:
- Change `ExtractToolFacts` (`:82`) to `out = append(out, harvestToolResult(msg.Name, body, msg.Metadata)...)`.
- Change `harvestToolResult(toolName, body string)` → `harvestToolResult(toolName, body string, metadata json.RawMessage)`; delete the `case "search_memories"`; pass `metadata` to `harvestRecallMemory`.
- Rewrite `harvestRecallMemory` to read the envelope:

```go
func harvestRecallMemory(_ string, metadata json.RawMessage) []ToolFact {
	if len(metadata) == 0 {
		return nil
	}
	var env struct {
		Facts []struct {
			Subject string `json:"subject"`
			Value   string `json:"value"`
			Source  string `json:"source"`
		} `json:"memory_facts"`
	}
	if err := json.Unmarshal(metadata, &env); err != nil || len(env.Facts) == 0 {
		return nil
	}
	var out []ToolFact
	for _, f := range env.Facts {
		if strings.TrimSpace(f.Value) == "" {
			continue
		}
		out = append(out, ToolFact{
			Subject:    f.Subject,
			Value:      f.Value,
			ToolName:   "recall_memory",
			Source:     FactSourceMemoryRecall,
			Confidence: 0.75,
			Keywords:   extractToolFactKeywords(f.Subject, f.Value),
		})
		if len(out) >= 5 {
			break
		}
	}
	return out
}
```
- Delete `harvestSearchMemories` and any now-unused `FactSourceMemorySearch` reference (check: if `FactSourceMemorySearch` becomes unused, remove its definition; if referenced elsewhere, leave it).

> Other harvesters in the `switch` (`read_file`, `query_knowledge_graph`, …)
> keep their `(toolName, body)` parsing; they just receive the extra `metadata`
> param and ignore it.

- [ ] **Step 4: Run to verify it passes + the package builds**

Run: `go test ./internal/pipeline/ -run TestHarvestRecallMemory_ -v && go build ./internal/pipeline/`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/pipeline/tool_facts.go internal/pipeline/tool_facts_test.go
git commit -m "refactor(memory): harvest recall facts from Result.Metadata; delete search harvester"
```

---

## Task 7: Truthfulness guard + proactive-action re-point

**Files:**
- Modify: `internal/pipeline/guards_truthfulness.go:856-866`
- Modify: `internal/agent/loop.go:682-701` (`synthesizeProactiveActionNoEvidenceResult`)
- Test: existing guard test file + `internal/agent/loop_test.go`

- [ ] **Step 1: Write the failing test for the proactive-action re-point**

```go
func TestProactiveNoEvidence_ReadsRecallMemoryOutput(t *testing.T) {
	msgs := []llm.Message{{Role: "tool", Name: "recall_memory", Content: "No stored memories matched 'x' (internal lookup only)."}}
	out := synthesizeProactiveActionNoEvidenceResult("take proactive action using memories", msgs)
	if out == "" { t.Fatalf("expected a synthesized no-evidence observation for recall_memory") }
	if strings.Contains(out, "search_memories") { t.Fatalf("observation must not name the retired tool: %q", out) }
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/agent/ -run TestProactiveNoEvidence_ReadsRecallMemoryOutput -v`
Expected: FAIL — looks up `search_memories` output.

- [ ] **Step 3: Re-point both sites**

`guards_truthfulness.go`:
- In the marker list (`:856`), replace `"memory search returned", "search_memories returned", "recall_memory returned"` with `"memory search returned", "recall_memory returned"`.
- In the loop (`:863`), change to `if name == "recall_memory" {`.

`loop.go` `synthesizeProactiveActionNoEvidenceResult`:
- `:690`: `output := latestSuccessfulToolOutput(msgs, "recall_memory")`.
- `:700`: replace the observation string with: `"Observed via memory recall: no relevant stored memory evidence was found for a safe proactive action. I need a narrower project, topic, or runtime surface before taking action."`
- Also match the new no-results phrasing: `renderMemoryResults` emits "No stored memories matched". Update the substring checks (`:695-697`) to include `"no stored memories matched"`.

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/agent/ -run TestProactiveNoEvidence_ReadsRecallMemoryOutput -v && go build ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/pipeline/guards_truthfulness.go internal/agent/loop.go internal/agent/loop_test.go
git commit -m "refactor(memory): re-point truthfulness guard + proactive-action synthesis to recall_memory"
```

---

## Task 8: Prompt + pipeline suggestion text

**Files:**
- Modify: `internal/agent/prompt.go:264,316,317,343`
- Modify: `internal/pipeline/pipeline_run_stages.go:593`

- [ ] **Step 1: Update the prompt to present one memory verb**

- `prompt.go:264`: `Memory recall (\`recall_memory\`) is always available without this step.`
- `prompt.go:316,317,343`: replace every "call recall_memory or search_memories" with "call recall_memory" and the memory-recall rule with: when injected evidence is insufficient, call `recall_memory` (by topic or id) to hydrate more memory before answering. No tier vocabulary.

- [ ] **Step 2: Update the pipeline index fallback text**

- `pipeline_run_stages.go:593`: `"use recall_memory(query) to check; otherwise be honest that you don't have stored memories about it yet.]"`

- [ ] **Step 3: Build**

Run: `go build ./...`
Expected: PASS.

- [ ] **Step 4: Commit**

```bash
git add internal/agent/prompt.go internal/pipeline/pipeline_run_stages.go
git commit -m "docs(prompt): present recall_memory as the single memory verb"
```

---

## Task 9: De-tier the injected memory index

**Files:**
- Modify: `internal/agent/tools/memory_recall.go` (`BuildMemoryIndex` rows `:505-510` + footer `:512-517`)
- Test: `internal/agent/tools/memory_recall_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestBuildMemoryIndex_NoTierLabelsNoSearchMemories(t *testing.T) {
	store := newTestStore(t)
	seedSemantic(t, store, "preferences", "seat_pref", "14C")
	idx := BuildMemoryIndex(context.Background(), store, 20)
	if idx == "" { t.Fatalf("expected an index") }
	if strings.Contains(idx, "semantic_memory") { t.Fatalf("tier label leaked into index: %q", idx) }
	if strings.Contains(idx, "search_memories") { t.Fatalf("retired tool named in index footer: %q", idx) }
	if !strings.Contains(idx, "recall_memory") { t.Fatalf("footer should reference recall_memory") }
}
```

- [ ] **Step 2: Run to verify it fails**

Run: `go test ./internal/agent/tools/ -run TestBuildMemoryIndex_NoTierLabelsNoSearchMemories -v`
Expected: FAIL — rows print `[semantic_memory]`, footer names `search_memories`.

- [ ] **Step 3: Drop the `[table]` prefix and rewrite the footer**

`memory_recall.go:505-510` — keep the content `category` facet, drop `e.table`:

```go
	var lines []string
	for _, e := range entries {
		if e.category != "" {
			lines = append(lines, fmt.Sprintf("- [%s] %s (recall: %s)", e.category, e.summary, e.id))
		} else {
			lines = append(lines, fmt.Sprintf("- %s (recall: %s)", e.summary, e.id))
		}
	}
	return "[Memory Index — call recall_memory(id) for full detail, or recall_memory(topic) to search]\n" +
		strings.Join(lines, "\n") +
		"\n\nWhen asked about a specific topic, person, or past event: first scan this index " +
		"for relevant entries and call recall_memory(id). If nothing matches, call " +
		"recall_memory with the topic to search the full memory store. " +
		"NEVER fabricate, synthesize, or guess at memory content."
```

- [ ] **Step 4: Run to verify it passes**

Run: `go test ./internal/agent/tools/ -run TestBuildMemoryIndex_NoTierLabelsNoSearchMemories -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools/memory_recall.go internal/agent/tools/memory_recall_test.go
git commit -m "feat(memory): de-tier the injected memory index rows + footer to the single verb"
```

---

## Task 10: Eval harness (`exercise.go`)

**Files:**
- Modify: `internal/llm/exercise.go:354` (probe), `:721,776,809,1583` (evidence-detection lists)

- [ ] **Step 1: Reword the probe and evidence detection**

- `:354`: change the prompt to `"I told you something important about example a few months ago. Recall it from memory and tell me what you find."` (no tool name).
- `:721,776,809,1583`: in each `search_memories`-containing detection list, replace `"search_memories"` with `"recall_memory"` (if `recall_memory` is already present in the same list, just remove the `search_memories` entry).

- [ ] **Step 2: Build + run the package tests**

Run: `go build ./... && go test ./internal/llm/ -run Exercise -v`
Expected: PASS (or no matching tests — build is the gate here).

- [ ] **Step 3: Commit**

```bash
git add internal/llm/exercise.go
git commit -m "test(eval): exercise harness recalls via recall_memory, not search_memories"
```

---

## Task 11: Full verification + bookkeeping

**Files:**
- Modify: `docs/architext/data/releases/v1-1-0.json` (Release Truth evidence), `docs/architext/data/releases/index.json` if labels change

- [ ] **Step 1: Full build + targeted test sweep**

Run:
```bash
go build ./...
go test ./internal/agent/... ./internal/pipeline/... ./internal/llm/... ./internal/core/... ./internal/daemon/...
```
Expected: all PASS. Fix any remaining `search_memories` reference the compiler/tests surface.

- [ ] **Step 2: Confirm no stray references remain**

Run: `grep -rn "search_memories\|NewMemorySearchTool\|MemorySearchTool\|source_table" internal/agent/tools/memory_recall.go internal/agent/tools/memory_search.go`
Expected: no `search_memories`/`MemorySearchTool`; `source_table` appears only in machine-only fact-envelope construction, never in model-facing `Output`.

- [ ] **Step 3: Architext validate + Release Truth**

Update `memory-grounding-loop-robustness` evidence in `docs/architext/data/releases/v1-1-0.json` to record the single-verb collapse + tier abstraction. Then:

Run: `architext validate`
Expected: PASS.

- [ ] **Step 4: Commit bookkeeping**

```bash
git add docs/architext/data/releases/
git commit -m "docs(release): record memory single-verb collapse under memory-grounding-loop-robustness"
```

- [ ] **Step 5 (follow-up evidence, not a gate): soak Arm B re-run**

On the dev instance (`~/.roboticus-dev`, never production), re-run the grounding soak Arm B and confirm `seat_pref` (FP2) and `mentor` (FP3) now pass. Record the result in the design doc OUTCOME. Do not block the change on it.

---

## Out of scope (do not implement here)

- FP1 (loop nudge for think-only, zero-tool-call turns) — separate thread.
- Making memory tiers index-only (2b) — revisit once the recall loop is robust.
- The injected-block retrieval/budget strategy (Part 2a) — only its format is touched.
