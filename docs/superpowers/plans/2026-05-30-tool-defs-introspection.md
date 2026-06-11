# Tool-defs introspection (catalog → on-demand hydration) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the all-schemas-resident per-turn tool surface with a thin embedder-ranked tool catalog + a small native head + a `request_tools` hydration meta-tool, removing the context-budget bulk and the recall ceiling without weakening native tool-calling.

**Architecture:** The per-turn tool surface splits into three bands — resident-native (`AlwaysInclude` + memory-recall floor + a fixed native head of the top embedder-ranked tail + the `request_tools` meta-tool), a thin **catalog** (names + one-line descriptions of the remaining ranked tools, injected as a system block like the memory index), and **hydrated** tools the model pulls via `request_tools`. Hydration appends to `session.SelectedToolDefs()` through a per-turn hook on `tools.Context`; the ReAct loop re-syncs the context builder's tool surface from the session each iteration so hydrated tools become natively callable on the next inference.

**Tech Stack:** Go; `internal/agent/tools` (ranking/registry/tools), `internal/agent` (context builder, ReAct loop, prompt), `internal/daemon` (adapter wiring), `internal/pipeline` (tool-pruning stage), `internal/session`.

**Design source:** `docs/superpowers/specs/2026-05-30-tool-defs-introspection-design.md`. Decision: behavioral-correctness now-item for v1.1.0.

---

## File structure

- `internal/agent/tools/tool_search.go` — add `defaultNativeHead` const + `ToolCatalogEntry` type; `SearchAndPruneWithCatalog` returns native ranked set + catalog band.
- `internal/agent/tools/prune.go` — add `SelectToolDefsWithCatalog(...) ([]llm.ToolDef, []ToolCatalogEntry, ToolSearchStats)`; keep `SelectToolDefs` as a thin wrapper.
- `internal/agent/tools/registry.go` — add `MemoryRecallFloor()` (the first-class hard-floor names) + `DefsFor(names)` helper.
- `internal/agent/tools/request_tools.go` (CREATE) — `RequestToolsTool` (`request_tools`).
- `internal/agent/tools/tool.go` — add `RequestTools func([]string) ([]string, []string)` hook field to `Context`.
- `internal/agent/context.go` — add `toolCatalog string` + `SetToolCatalog`; inject as a system block (token-capped) like `memoryIndex`; in `BuildRequest`, refresh `toolDefs` from the session's current selected set when present.
- `internal/agent/loop.go` — per-iteration tool-surface re-sync; build and set the `RequestTools` hook on the tool `Context`; exempt `request_tools` from duplicate-suppression.
- `internal/agent/prompt.go` — `buildToolUseBlock` gains catalog/`request_tools` guidance.
- `internal/daemon/daemon_adapters.go` — use `SelectToolDefsWithCatalog`; set catalog on the context builder; register `RequestToolsTool`; ensure memory-recall floor in `AlwaysInclude`.
- `internal/pipeline/pipeline_run_stages.go` / pruner adapter — surface the catalog band onto the session.
- Tests alongside each.

---

### Task 1: Native-head constant + catalog-returning ranker

**Files:**
- Modify: `internal/agent/tools/tool_search.go`
- Test: `internal/agent/tools/tool_search_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestSearchAndPruneWithCatalog_HeadAndCatalogSplit(t *testing.T) {
	// 1 pinned + several scored tools; native band = pinned + top defaultNativeHead,
	// catalog = the ranked remainder as name+description entries (no overlap).
	tools := makeScoredDescriptors(t, 10) // helper: 10 descriptors d0..d9 with descending embeddings
	cfg := ToolSearchConfig{TopK: 15, TokenBudget: 100000, AlwaysInclude: []string{"d0"}}
	q := queryAligned(t) // embedding aligned so d1..d9 rank by index
	native, catalog := SearchAndPruneWithCatalog(tools, q, cfg)

	nativeNames := rankedNames(native)
	if !contains(nativeNames, "d0") {
		t.Fatal("pinned tool must be in the native band")
	}
	nonPinnedNative := 0
	for _, n := range nativeNames {
		if n != "d0" {
			nonPinnedNative++
		}
	}
	if nonPinnedNative != defaultNativeHead {
		t.Fatalf("native head = %d non-pinned tools, want %d", nonPinnedNative, defaultNativeHead)
	}
	for _, e := range catalog {
		if contains(nativeNames, e.Name) {
			t.Fatalf("catalog entry %q duplicates a native tool", e.Name)
		}
		if e.Description == "" {
			t.Fatalf("catalog entry %q has no description", e.Name)
		}
	}
	if len(native)+len(catalog) != len(tools) {
		t.Fatalf("native(%d)+catalog(%d) != total(%d)", len(native), len(catalog), len(tools))
	}
}
```

(If `makeScoredDescriptors`/`queryAligned`/`rankedNames`/`contains` helpers don't exist, add them to the test file: build `*ToolDescriptor` values with `Name`, `Description: "desc of "+name`, `TokenCost: 50`, and `Embedding` vectors so cosine similarity is strictly decreasing d1>d2>...; `queryAligned` returns the d1 vector.)

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/agent/tools/ -run TestSearchAndPruneWithCatalog_HeadAndCatalogSplit -v`
Expected: FAIL — `SearchAndPruneWithCatalog` / `defaultNativeHead` / `ToolCatalogEntry` undefined.

- [ ] **Step 3: Implement**

In `tool_search.go` add near `DefaultToolSearchConfig`:

```go
// defaultNativeHead is how many top embedder-ranked non-pinned tools are sent
// to the model as full native schemas each turn. The rest become the catalog
// the model can hydrate on demand via request_tools. Small to keep the resident
// surface thin while covering the common "turn needs the obvious tool" case.
const defaultNativeHead = 5

// ToolCatalogEntry is a thin, embedder-ranked catalog row: enough for the model
// to decide whether to hydrate the full schema via request_tools, no schema.
type ToolCatalogEntry struct {
	Name        string
	Description string
}
```

Add a catalog-returning variant that reuses the existing ranking + pinned-first budget logic:

```go
// SearchAndPruneWithCatalog ranks tools (embedder cosine, identical to
// SearchAndPrune) and splits them into a native band (always-include pinned +
// the top defaultNativeHead non-pinned within TopK/budget) and a catalog band
// (every remaining ranked tool as a name+description entry). Reachability of
// catalog tools never depends on ranking quality — only their ordering does.
func SearchAndPruneWithCatalog(tools []*ToolDescriptor, queryEmbedding []float32, config ToolSearchConfig) ([]RankedTool, []ToolCatalogEntry) {
	headCfg := config
	headCfg.TopK = len(config.AlwaysInclude) + defaultNativeHead
	native, _ := SearchAndPrune(tools, queryEmbedding, headCfg)

	inNative := make(map[string]struct{}, len(native))
	for _, r := range native {
		inNative[r.Descriptor.Name] = struct{}{}
	}
	// Catalog = all ranked tools not in the native band, in ranked order.
	ranked := RankTools(tools, queryEmbedding, config)
	catalog := make([]ToolCatalogEntry, 0, len(ranked))
	for _, r := range ranked {
		if _, ok := inNative[r.Descriptor.Name]; ok {
			continue
		}
		catalog = append(catalog, ToolCatalogEntry{Name: r.Descriptor.Name, Description: r.Descriptor.Description})
	}
	return native, catalog
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/agent/tools/ -run TestSearchAndPruneWithCatalog_HeadAndCatalogSplit -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools/tool_search.go internal/agent/tools/tool_search_test.go
git commit -m "feat(tools): embedder-ranked native-head + catalog split for tool surface"
```

---

### Task 2: `SelectToolDefsWithCatalog` entrypoint

**Files:**
- Modify: `internal/agent/tools/prune.go`
- Test: `internal/agent/tools/prune_test.go` (create if absent)

- [ ] **Step 1: Write the failing test**

```go
func TestSelectToolDefsWithCatalog_NativeCallableCatalogThin(t *testing.T) {
	reg := NewRegistry()
	// Register the memory-recall floor + several extra tools (use existing builtins
	// or test stubs implementing the Tool interface).
	registerTestTools(t, reg, "recall_memory", "search_memories", "alpha_tool", "beta_tool", "gamma_tool", "delta_tool", "epsilon_tool", "zeta_tool", "eta_tool")
	cfg := DefaultToolSearchConfig()
	defs, catalog, _ := SelectToolDefsWithCatalog(context.Background(), reg, nil, "use the zeta tool", cfg)

	// Native defs carry full schemas (Parameters present) and include the floor.
	if !defsContain(defs, "recall_memory") || !defsContain(defs, "search_memories") {
		t.Fatal("memory-recall floor must be in the native defs")
	}
	for _, d := range defs {
		if d.Function.Parameters == nil {
			t.Fatalf("native def %q missing schema", d.Function.Name)
		}
	}
	// Catalog rows have no schema, just name+description, and don't duplicate native.
	for _, e := range catalog {
		if defsContain(defs, e.Name) {
			t.Fatalf("catalog %q duplicates a native def", e.Name)
		}
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/agent/tools/ -run TestSelectToolDefsWithCatalog_NativeCallableCatalogThin -v`
Expected: FAIL — `SelectToolDefsWithCatalog` undefined.

- [ ] **Step 3: Implement**

In `prune.go`, factor the descriptor/embedding prep out of `SelectToolDefs` and add:

```go
// SelectToolDefsWithCatalog is SelectToolDefs plus the catalog band: the native
// defs are full-schema, directly callable; the catalog is the embedder-ranked
// remainder as thin name+description rows for request_tools hydration.
func SelectToolDefsWithCatalog(ctx context.Context, registry *Registry, ec *llm.EmbeddingClient, query string, config ToolSearchConfig) ([]llm.ToolDef, []ToolCatalogEntry, ToolSearchStats) {
	if registry == nil {
		return nil, nil, ToolSearchStats{}
	}
	descriptors := registry.Descriptors()
	if len(descriptors) == 0 {
		return nil, nil, ToolSearchStats{}
	}
	queryEmbedding := embedQuery(ctx, ec, query) // extracted helper (was inline in SelectToolDefs)
	native, catalog := SearchAndPruneWithCatalog(descriptors, queryEmbedding, config)
	_, stats := SearchAndPrune(descriptors, queryEmbedding, config) // stats parity
	defs := defsFromRanked(registry, native) // extracted helper (was inline loop building llm.ToolDef)
	return defs, catalog, stats
}
```

Refactor `SelectToolDefs` to call `embedQuery` + `defsFromRanked` (no behavior change). Keep `SelectToolDefs` as the existing single-band entrypoint.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/agent/tools/ -run 'TestSelectToolDefs' -v`
Expected: PASS (new test + existing SelectToolDefs tests still green).

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools/prune.go internal/agent/tools/prune_test.go
git commit -m "feat(tools): SelectToolDefsWithCatalog returns native defs + thin catalog"
```

---

### Task 3: Memory-recall first-class floor

**Files:**
- Modify: `internal/agent/tools/registry.go`
- Test: `internal/agent/tools/registry_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestMemoryRecallFloor_IsFirstClassRegardlessOfConfig(t *testing.T) {
	floor := MemoryRecallFloor()
	for _, want := range []string{"recall_memory", "search_memories"} {
		found := false
		for _, n := range floor { if n == want { found = true } }
		if !found {
			t.Fatalf("%q must be in the memory-recall floor", want)
		}
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/agent/tools/ -run TestMemoryRecallFloor -v`
Expected: FAIL — `MemoryRecallFloor` undefined.

- [ ] **Step 3: Implement**

In `registry.go`:

```go
// memoryRecallFloor names the memory tools that must always be resident-native
// and directly callable, independent of operator AlwaysInclude config. Memory
// recall is a first-class capability at all times; it is never demoted into the
// catalog/hydration band.
var memoryRecallFloor = []string{"recall_memory", "search_memories", "get_memory_stats"}

// MemoryRecallFloor returns the always-resident memory-recall tool names.
func MemoryRecallFloor() []string {
	return append([]string(nil), memoryRecallFloor...)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/agent/tools/ -run TestMemoryRecallFloor -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools/registry.go internal/agent/tools/registry_test.go
git commit -m "feat(tools): memory-recall first-class floor (force-resident, never catalog-only)"
```

---

### Task 4: `request_tools` hydration meta-tool + Context hook

**Files:**
- Modify: `internal/agent/tools/tool.go` (add hook field to `Context`)
- Create: `internal/agent/tools/request_tools.go`
- Test: `internal/agent/tools/request_tools_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestRequestToolsTool_HydratesKnownAndReportsUnknown(t *testing.T) {
	var loadedArg []string
	tctx := &Context{
		RequestTools: func(names []string) (loaded, unknown []string) {
			loadedArg = names
			for _, n := range names {
				if n == "calendar_read" {
					loaded = append(loaded, n)
				} else {
					unknown = append(unknown, n)
				}
			}
			return loaded, unknown
		},
	}
	tool := &RequestToolsTool{}
	res, err := tool.Execute(context.Background(), `{"names":["calendar_read","bogus_tool"]}`, tctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(loadedArg) != 2 {
		t.Fatalf("hook should receive both names, got %v", loadedArg)
	}
	if !strings.Contains(res.Output, "calendar_read") {
		t.Fatalf("output should confirm the loaded tool, got %q", res.Output)
	}
	if !strings.Contains(res.Output, "bogus_tool") {
		t.Fatalf("output should report the unknown name, got %q", res.Output)
	}
}

func TestRequestToolsTool_NoHookIsGracefulNotPanic(t *testing.T) {
	tool := &RequestToolsTool{}
	if _, err := tool.Execute(context.Background(), `{"names":["x"]}`, &Context{}); err != nil {
		t.Fatalf("missing hook must degrade gracefully, got error: %v", err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/agent/tools/ -run TestRequestToolsTool -v`
Expected: FAIL — `RequestToolsTool` / `Context.RequestTools` undefined.

- [ ] **Step 3: Implement**

In `tool.go`, add to `Context`:

```go
	// RequestTools hydrates catalog tools into the live per-turn surface. Set by
	// the ReAct loop (closes over session + registry + embedder). Returns the
	// names actually loaded and any unknown names. Nil when hydration is not
	// wired (tests, non-loop callers) — request_tools degrades gracefully.
	RequestTools func(names []string) (loaded []string, unknown []string)
```

Create `request_tools.go`:

```go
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
```

(Embedder-nearest "did you mean" suggestions live in the loop's hook, where the registry + embedder are available — see Task 6.)

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/agent/tools/ -run TestRequestToolsTool -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools/tool.go internal/agent/tools/request_tools.go internal/agent/tools/request_tools_test.go
git commit -m "feat(tools): request_tools hydration meta-tool + Context.RequestTools hook"
```

---

### Task 5: ContextBuilder catalog block + per-iteration tool refresh

**Files:**
- Modify: `internal/agent/context.go`
- Test: `internal/agent/context_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestBuildRequest_InjectsToolCatalogBlockAndRefreshesFromSession(t *testing.T) {
	cb := NewContextBuilder(/* existing minimal config used by sibling tests */)
	cb.SetToolCatalog("Tool catalog (call request_tools to load):\n- calendar_read — read calendar events")
	cb.SetTools([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})
	sess := newTestSession(t)
	// Simulate mid-turn hydration: the session's selected set grew.
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "calendar_read"}},
	})
	req := cb.BuildRequest(sess)

	if !systemContains(req.Messages, "Tool catalog") || !systemContains(req.Messages, "calendar_read — read calendar events") {
		t.Fatal("tool catalog block must be injected as a system message")
	}
	if !toolsContain(req.Tools, "calendar_read") {
		t.Fatal("BuildRequest must reflect the session's current selected tools (hydrated mid-turn)")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/agent/ -run TestBuildRequest_InjectsToolCatalogBlockAndRefreshesFromSession -v`
Expected: FAIL — `SetToolCatalog` undefined / tools not refreshed from session.

- [ ] **Step 3: Implement**

In `context.go`: add field `toolCatalog string` and `ContextKindToolCatalog` (mirror `ContextKindMemoryIndex`). Add:

```go
// SetToolCatalog sets the thin tool catalog block (names + one-line
// descriptions) injected as a system message so the model can see what it may
// hydrate via request_tools.
func (cb *ContextBuilder) SetToolCatalog(catalog string) { cb.toolCatalog = catalog }
```

In `buildRequestFromMessages`, where the session is available, refresh the tool surface from the session's current selected set (so mid-turn hydration takes effect), then account/inject the catalog like `memoryIndex`:

```go
// Prefer the session's current selected tools so mid-turn request_tools
// hydration is reflected on the next iteration. Falls back to the statically
// set toolDefs when the session has no per-turn selection.
if sel := session.SelectedToolDefs(); len(sel) > 0 {
	cb.toolDefs = sel
}
...
if cb.toolCatalog != "" {
	catalog := cb.toolCatalog
	if catTokens := cb.estimateTokens(catalog); catTokens > budget/8 {
		catalog = memory.CompactText(catalog, budget/8) // cap so the catalog can't itself overflow
	}
	if strings.TrimSpace(catalog) != "" {
		toolTokCount += cb.estimateTokens(catalog)
		result = append(result, llm.Message{Role: "system", Content: catalog, ContextKind: llm.ContextKindToolCatalog})
	}
}
```

(Place the refresh before `toolTokCount` is computed at `context.go:539` so accounting uses the refreshed set.)

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/agent/ -run TestBuildRequest_InjectsToolCatalogBlockAndRefreshesFromSession -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/context.go internal/agent/context_test.go
git commit -m "feat(agent): inject tool catalog block + refresh tool surface from session per turn"
```

---

### Task 6: Loop wiring — hydration hook + duplicate-suppression exemption

**Files:**
- Modify: `internal/agent/loop.go`
- Test: `internal/agent/loop_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestLoop_RequestToolsHook_HydratesSessionSelectedDefs(t *testing.T) {
	reg := tools.NewRegistry()
	registerTestTools(t, reg, "recall_memory", "calendar_read")
	sess := newTestSession(t)
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	hook := buildRequestToolsHook(context.Background(), sess, reg, nil) // function under test
	loaded, unknown := hook([]string{"calendar_read", "nope"})

	if len(loaded) != 1 || loaded[0] != "calendar_read" {
		t.Fatalf("loaded = %v, want [calendar_read]", loaded)
	}
	if len(unknown) != 1 || unknown[0] != "nope" {
		t.Fatalf("unknown = %v, want [nope]", unknown)
	}
	if !defsContain(sess.SelectedToolDefs(), "calendar_read") {
		t.Fatal("hydration must append the loaded tool to session.SelectedToolDefs")
	}
	if !defsContain(sess.SelectedToolDefs(), "recall_memory") {
		t.Fatal("hydration must not drop already-selected tools")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/agent/ -run TestLoop_RequestToolsHook -v`
Expected: FAIL — `buildRequestToolsHook` undefined.

- [ ] **Step 3: Implement**

In `loop.go` add:

```go
// buildRequestToolsHook returns the request_tools hydration closure for a turn.
// It resolves names against the FULL registry (dispatch already resolves by
// name), appends matching defs to the session's selected set (dedup), and
// reports unknown names. Unknown-name "did you mean" ranking can reuse the
// embedder via tools.SelectToolDefs; kept minimal here.
func buildRequestToolsHook(ctx context.Context, session *Session, reg *tools.ToolRegistry, _ *llm.EmbeddingClient) func([]string) ([]string, []string) {
	return func(names []string) (loaded, unknown []string) {
		current := session.SelectedToolDefs()
		have := make(map[string]struct{}, len(current))
		for _, d := range current {
			have[d.Function.Name] = struct{}{}
		}
		for _, name := range names {
			name = strings.TrimSpace(name)
			tool := reg.Get(name)
			if tool == nil {
				unknown = append(unknown, name)
				continue
			}
			if _, dup := have[name]; !dup {
				current = append(current, reg.DefFor(name)) // DefFor: build llm.ToolDef from a registered tool
				have[name] = struct{}{}
			}
			loaded = append(loaded, name)
		}
		session.SetSelectedToolDefs(current)
		return loaded, unknown
	}
}
```

Wire the hook into the tool `Context` where the loop constructs it (search `tools.Context{` in `loop.go`): set `RequestTools: buildRequestToolsHook(ctx, session, l.tools, l.embed)`. Add `reg.DefFor(name)` to `registry.go` (build one `llm.ToolDef` from a registered tool, reusing the same shape as `ToolDefs()`).

Exempt `request_tools` from duplicate-suppression: in the suppression path (`loop.go` ~2300, `addToolResultAndRecord`/suppress duplicate failed call), skip suppression when `tc.Function.Name == "request_tools"` (it is a legitimate repeatable observe step).

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/agent/ -run TestLoop_RequestToolsHook -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/loop.go internal/agent/registry*.go internal/agent/loop_test.go
git commit -m "feat(agent): wire request_tools hydration hook into the ReAct loop"
```

---

### Task 7: Prompt guidance for the catalog

**Files:**
- Modify: `internal/agent/prompt.go` (`buildToolUseBlock`)
- Test: `internal/agent/prompt_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestBuildSystemPrompt_ExplainsToolCatalogHydration(t *testing.T) {
	cfg := PromptConfig{AgentName: "Roboticus", ToolNames: []string{"recall_memory"}}
	prompt := BuildSystemPrompt(cfg)
	low := strings.ToLower(prompt)
	if !strings.Contains(low, "request_tools") || !strings.Contains(low, "catalog") {
		t.Fatal("tool-use guidance must explain hydrating catalog tools via request_tools")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/agent/ -run TestBuildSystemPrompt_ExplainsToolCatalogHydration -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

In `buildToolUseBlock` add one concise line (no behavior beyond text):

```go
sb.WriteString("\nSome tools are listed in a Tool catalog rather than offered directly. To use a catalog tool, first call `request_tools` with its exact catalog name(s); it becomes directly callable on your next step. Memory recall (`recall_memory`, `search_memories`) is always available without this step.\n")
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/agent/ -run TestBuildSystemPrompt_ExplainsToolCatalogHydration -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/agent/prompt.go internal/agent/prompt_test.go
git commit -m "feat(agent): prompt guidance for catalog tool hydration via request_tools"
```

---

### Task 8: Daemon adapter + pipeline wiring (production path)

**Files:**
- Modify: `internal/daemon/daemon_adapters.go`
- Modify: `internal/pipeline/pipeline_run_stages.go` (and the pruner adapter if it owns selection)
- Modify: `internal/session/session.go` (add `toolCatalog` carry if the pruner sets it on the session)
- Test: `internal/daemon/daemon_adapters_test.go`

- [ ] **Step 1: Write the failing test**

```go
func TestBuildAgentContext_SetsCatalogAndRegistersRequestTools(t *testing.T) {
	// Build the context for a session whose registry has more tools than the
	// native head; assert (a) request_tools is in the native tool surface,
	// (b) a non-head tool appears in the catalog block, not the native defs.
	cb := buildAgentContextForTest(t /* helper wiring a registry with >native-head tools */)
	req := cb.BuildRequest(testSession(t))
	if !toolsContain(req.Tools, "request_tools") {
		t.Fatal("request_tools must be resident-native")
	}
	if !systemContains(req.Messages, "Tool catalog") {
		t.Fatal("catalog block must be present when tools exceed the native head")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/daemon/ -run TestBuildAgentContext_SetsCatalogAndRegistersRequestTools -v`
Expected: FAIL.

- [ ] **Step 3: Implement**

- Register `&tools.RequestToolsTool{}` where the daemon builds its registry (search the registry-construction site that registers `IntrospectionTool`, builtins, etc.), and add it to `AlwaysInclude` (it must be resident-native every turn). Add the memory-recall floor names to `AlwaysInclude` defensively via `appendAlwaysInclude(cfg.AlwaysInclude, tools.MemoryRecallFloor()...)`.
- In `buildAgentContext` (`daemon_adapters.go:814-829`), when selecting tools, call `SelectToolDefsWithCatalog` instead of `SelectToolDefs`; render the catalog band to a block string (`"Tool catalog (call request_tools to load a tool by name):\n- <name> — <description>\n..."`) and `ctxBuilder.SetToolCatalog(block)`. Keep `ctxBuilder.SetTools(nativeDefs)`.
- When the pipeline pruner pre-selected the set (`sess.SelectedToolDefs() != nil`), also derive + set the catalog there. If the pruner stage (`pipeline_run_stages.go stageToolPruning`) owns selection, have it compute the catalog and store it on the session (`session.SetToolCatalog`/`ToolCatalog`), and have the adapter read it — mirror the configured-access/memory-index pipeline-owned pattern. Add `toolCatalog string` + setter/getter to `session.go` if the pipeline path is used.
- Emit a trace annotation `tool_search.catalog_size` (Rule 14 triage).

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/daemon/ -run TestBuildAgentContext_SetsCatalogAndRegistersRequestTools -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/daemon/daemon_adapters.go internal/pipeline/pipeline_run_stages.go internal/session/session.go internal/daemon/daemon_adapters_test.go
git commit -m "feat(daemon): wire catalog + request_tools into the production tool surface"
```

---

### Task 9: Recall-ceiling regression + full verification

**Files:**
- Test: `internal/agent/tools/tool_search_test.go` (recall-ceiling), then full suite.

- [ ] **Step 1: Recall-ceiling regression test**

```go
func TestCatalog_NonHeadToolIsReachableViaHydration(t *testing.T) {
	reg := NewRegistry()
	registerTestTools(t, reg, append(MemoryRecallFloor(), "a","b","c","d","e","f","g","calendar_read")...)
	cfg := DefaultToolSearchConfig()
	defs, catalog, _ := SelectToolDefsWithCatalog(context.Background(), reg, nil, "totally unrelated query", cfg)
	if defsContain(defs, "calendar_read") {
		t.Skip("calendar_read landed in the native head for this query; ceiling not exercised")
	}
	inCatalog := false
	for _, e := range catalog { if e.Name == "calendar_read" { inCatalog = true } }
	if !inCatalog {
		t.Fatal("a non-head tool MUST be reachable via the catalog (no recall ceiling)")
	}
}
```

- [ ] **Step 2: Run targeted + full suites**

Run:
```bash
go test ./internal/agent/... ./internal/daemon/... ./internal/pipeline/... ./internal/session/... 2>&1 | grep -E "^(ok|FAIL|--- FAIL)"
gofmt -l internal/agent internal/daemon internal/pipeline internal/session
go vet ./internal/agent/... ./internal/daemon/... ./internal/pipeline/...
```
Expected: all `ok`, gofmt empty, vet clean.

- [ ] **Step 3: Commit**

```bash
git add -A
git commit -m "test(tools): recall-ceiling regression for catalog hydration"
```

---

### Task 10: Architext + Release Truth + live verification

- [ ] **Step 1:** Add Architext decision (`docs/architext/data/decisions.json`) `tool-surface-catalog-hydration` describing the catalog→hydration tool surface; update the model-inference flow / context-builder node if the catalog band is modeled. Run `architext validate`.
- [ ] **Step 2:** Record in `docs/architext/data/releases/v1-1-0.json` (manual-agent-exercise item / runtime-surfaces) + refresh `releases/index.json` lastUpdated. Run `architext validate`.
- [ ] **Step 3:** Live-verify against `~/.roboticus-dev` (build from repo root `go build -o /tmp/roboticus-dev-bin .`; `serve --config ~/.roboticus-dev/roboticus.toml --no-draw --quiet`): send a turn that needs a non-head tool; confirm via `/tmp/roboticus-dev.log` that the model called `request_tools` and then the hydrated tool, and the context-budget-exhausted warning at `context.go:720` no longer fires for ordinary turns. Stop the daemon.
- [ ] **Step 4:** Commit Architext + Release Truth.

---

## Self-review notes

- **Spec coverage:** native head (Task 1), catalog (Tasks 1–2,5,8), request_tools hydration (Tasks 3–4,6), memory-recall first-class floor (Task 3, Task 8 AlwaysInclude), embedder-only ranking (reuses `RankTools`, Tasks 1–2), recall-ceiling regression (Task 9), token cap on catalog (Task 5), prompt guidance (Task 7), Architext+Release (Task 10), telemetry (Tasks 8 trace).
- **Open wiring resolved:** hydration uses a `Context.RequestTools` hook (Task 4) + per-iteration refresh of the tool surface from `session.SelectedToolDefs()` in `BuildRequest` (Task 5); this is the mechanism the spec assumed but the codebase did not provide (cb.toolDefs was set once/turn; tctx had no session/registry).
- **Type consistency:** `SelectToolDefsWithCatalog` / `SearchAndPruneWithCatalog` / `ToolCatalogEntry{Name,Description}` / `Context.RequestTools func([]string)([]string,[]string)` / `reg.DefFor(name)` / `MemoryRecallFloor()` / `SetToolCatalog` used consistently across tasks.
- **Leak-guard interplay:** `SystemPromptLeakGuard` already retries on "## " prompt-section echoes; the catalog block header is plain ("Tool catalog ...", no "## "), so it does not false-trigger the leak guard.
