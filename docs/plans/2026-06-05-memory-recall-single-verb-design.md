# Memory recall as a single verb — design

**Date:** 2026-06-05
**Status:** Design (awaiting review) — implementation not started
**Branch:** `c/v1.1.0-program`
**Release Truth deliverable:** `memory-grounding-loop-robustness`

## Goal

Make agent memory retrieval robust for real users whose memory store outgrows the
injected memory-index budget, by collapsing the two memory tools
(`recall_memory`, `search_memories`) into a **single polymorphic retrieval verb**
that takes either a precise id or a topic/blurb and does the routing in code.

The model should never have to consciously choose a *tool*, a *memory tier*, or
even a *query* in order to pull from memory. Code owns retrieval, tool-routing,
and formatting; the model owns only selection and extraction (the genuine
judgment work — Rule 6: "if code can answer, code answers").

### Principle: tiering is abstracted away from agent awareness

The agent's relationship to memory is **purely transactional**: ask, receive,
store. It has no reason to know how the sausage is made. A human does not think
"now I will retrieve from short-term memory"; retrieval is unified and the
storage substrate is invisible. The agent sees one undifferentiated *memory*.

The memory tiers (`semantic`, `episodic`, `working`, `procedural`,
`relationship`, `knowledge_facts`) are an **internal organizational concern**,
and they are *retained* precisely because that internal structure does real work
the transaction must not see:

- **promotion / demotion** of entries between tiers as their importance changes;
- **scoring and reinforcement** (active recall already bumps confidence —
  `memory_recall.go:139-143,354-359`);
- **housekeeping** of high-acuity-but-bounded tiers (kept small, kept sharp);
- **segregation** of those from low-acuity-but-heavily-vetted, long-persisted
  entries earned by experience.

So tiering governs persistence duration, retrieval speed, and maintenance
cadence — and stays beneath the tool surface. Hiding the tiers from the agent is
not the same as removing them; the substrate keeps its structure, the
transaction just never sees it.

Concretely this means recall **never takes a tier as a parameter and never emits
a tier label**. The tier still shapes how code builds a preview and how the
index routes an id, but it stays beneath the tool surface. Two consequences for
this design:

- **Drop `source_table` from the `recall_memory` schema.** It is redundant — the
  `memory_index` already maps an id to its `source_table` (`memory_recall.go:72`),
  and topic search already scans all tiers (`:80-105`). Asking the model to name
  a tier both leaks the abstraction and duplicates what the index knows.
- **Result rows are `{rank, id, preview}` — no `source_table` field.** The tier
  is used internally to shape `preview`, but its name is not shown to the model.

## Background — the diagnosed failures

The 2026-06-03 cross-session grounding A/B (committed at `f409b80e`) rejected
index-only memory (2b) on `ollama/qwen3:14b` and, from DB ground truth,
identified the failure points in the recall loop:

- **FP2 — wrong-tool / give-up.** `recall_memory(id)` not-found returns a
  dead-end string (`memory_recall.go:104,130`) with no path forward. The model
  hits the wall and quits instead of searching by topic (the `seat_pref` miss).
  Root cause: a failed *id* lookup has **no query to fall back to** — an id is
  not a topic — so the fallback cannot live in the tool unless the tool also
  accepts a topic.
- **FP3 — extraction failure.** `search_memories` returns a raw
  `json.MarshalIndent` array dump (`memory_recall.go:361-365`); the value is
  present but buried in JSON. The model got "Found 2" and never extracted
  "Venkataraman" (the `mentor` miss). The tool description
  (`memory_recall.go:182-185`) also actively pushes a lossy second hop
  ("…IDs you can pass to recall_memory").

FP1 (think-only turns with **zero** tool calls — `home_city`, `project_codename`)
is **out of scope**: it is a loop-state-machine / model-reliability problem, not a
recall-loop problem, and is split into its own thread.

## Design

### One retrieval verb: `recall_memory(memory_id?, query?)`

`recall_memory` becomes the sole memory-retrieval tool. Resolution order in
`Execute`:

1. **`memory_id` present and resolves** (existing index → table lookup) → return
   that entry's full content. Precise id wins even if `query` is also supplied.
2. **`memory_id` missing/not-found, `query` present** → run the shared search
   routine → return a **legible, ranked top-N list** of candidate index entries,
   each `{rank, id, preview}` (no tier label — see the principle above; preview
   detail under "Preview shape" below), where
   `N` reuses the search limit (optional `limit`, default 10, max 25 — unchanged
   from `search_memories`). The model answers from the previews
   in one round-trip, or pulls a specific entry's full content via
   `recall_memory(id)` when a preview is promising but truncated (the escape
   hatch — not the default).
3. **Neither id nor query supplied** → backfill `query` from the last user
   message (see "Unconscious retrieval" below), then behave as (2).
4. **Bare id that misses, no query, nothing to backfill** → short guidance to
   retry with a topic (the only residual steer; you cannot search an id).
5. **Query yields nothing** → existing guidance: "answer from current context and
   provided context; do not tell the user a memory lookup failed"
   (`memory_recall.go:347-351`).

**Multi-match return policy: always a short ranked list (top N).** Code does not
guess which memory the user meant — that is a confabulation risk and correctness
is paramount here. The model selects and extracts from the ranked previews. No
ranking-gap threshold constant is required.

**Preview shape — tiny and value-shaped, per tier.** The initial recall package
must stay small so the model reasons over a compact ranked list and pulls full
content by id only when needed. So `preview` is **not** a blind content slice; it
is a per-tier salient projection built in `renderMemoryResults`:

The tier column is an **internal** input to `renderMemoryResults` — it decides
how the preview is projected. The tier name itself is never emitted in the
result row (see the tiering-abstraction principle).

| Tier (internal) | Preview projection |
|------|---------|
| `semantic_memory` | `key = value` (e.g. `seat_pref = 14C`) — *is* the answer |
| `knowledge_facts` | `subject relation object` (e.g. `mentor is Venkataraman`) — *is* the answer |
| `relationship_memory` | `entity (trust=…): <short summary>` |
| `procedural_memory` | `name (S success / F fail)` |
| `episodic_memory` / `working_memory` | classification/entry_type + first ~100 chars of content |

For the structured tiers (where the grounding facts live) the value rides in the
tiny preview, so the common case answers in **one** round-trip with no pull —
this, not the legible JSON formatting alone, is what closes the FP3 extraction
miss. Prose tiers stay small by snippet and use the `recall_memory(id)` pull for
full detail. The existing 300-char cap (`memory_recall.go:252-254`) becomes the
ceiling for the prose-snippet case, not the default for every tier.

**Schema/validation.** Add optional `query`; make `memory_id` optional; **remove
`source_table`** (the model never names a tier — the index resolves it). Express
"at least one of `memory_id` / `query` (or backfillable context)" by validating
in `Execute`, not via brittle JSON-schema `anyOf`. Rewrite the description to
present the tool as "recall by id **or** topic," with no mention of tiers.

### Retire `search_memories`

`search_memories(query)` becomes exactly `recall_memory(query)`, so it is
removed. All references are internal and in-repo, so they are updated atomically
in this change (no external consumer, no deprecation window, no alias band-aid).

Update sites:

| File | Change |
|------|--------|
| `internal/agent/tools/memory_recall.go` | Remove `MemorySearchTool`; lift its FTS+LIKE search into a shared `searchMemories(ctx, store, query, limit)` helper and a `renderMemoryResults(...)` legible renderer; add the `query` branch to `recall_memory`. |
| `internal/daemon/daemon.go:385-386`, `internal/daemon/benchmark_runtime.go:280-281` | Remove the `tools.Register(agenttools.NewMemorySearchTool(store))` lines (the actual registration sites). |
| `internal/agent/tools/registry.go:219` | Drop `search_memories` from `memoryRecallFloor`; keep `recall_memory`. |
| `internal/agent/tools/tool_search.go:161`, `internal/core/config_defaults.go:320` | Remove from always-include lists. |
| `internal/agent/tools/semantics.go:98` | Drop the `search_memories` case from `OperationMemoryRead`. |
| `internal/pipeline/guards_truthfulness.go:856,863` | Remove the `search_memories` disjunct (`recall_memory` already covered) and the "search_memories returned" evidence phrase. |
| `internal/pipeline/tool_facts.go` | Delete `harvestSearchMemories` and its `case "search_memories"`; rewrite `harvestRecallMemory` to read the fact envelope from `Result.Metadata` (see "Fact-harvesting" above); `ExtractToolFacts` passes `msg.Metadata` to `harvestToolResult`. |
| `internal/pipeline/pipeline_run_stages.go:593` | Reword the "use search_memories(query) to check" suggestion to `recall_memory`. |
| `internal/agent/loop.go:682-701` (`synthesizeProactiveActionNoEvidenceResult`) | Re-point `latestSuccessfulToolOutput("search_memories")` and the user-facing observation string to `recall_memory`. **Semantic site.** |
| `internal/agent/loop.go:2665` (`normalizeMemorySearchArgsFromSession`) | Re-point to `recall_memory`; trigger becomes "`recall_memory` called with empty `query` and no `memory_id`" → backfill `query` from last user content. Rename accordingly. **Semantic site.** |
| `internal/agent/prompt.go:264,316,317,343` | Present `recall_memory` as THE memory verb; drop `search_memories` mentions. |
| `internal/llm/exercise.go` (`:354` probe, `:721,776,809,1583` evidence lists) | Reword the probe prompt; detect `recall_memory` evidence instead of `search_memories`. |
| `internal/daemon/daemon_adapters.go:271` | Drop from the adapter list. |
| `internal/core/config.go:99` | Update the comment referencing `search_memories`. |

The two **semantic** sites (loop proactive-action, arg-backfill normalizer) are
behavior re-points, not pure renames, and get their own tests. The rest are
mechanical string/list updates covered by the retirement assertion test.

### Unconscious retrieval (the arg-backfill synergy)

After re-pointing `normalizeMemorySearchArgsFromSession`, a `recall_memory` call
with neither `memory_id` nor `query` is backfilled with the last user message as
the query. Combined with id-or-topic polymorphism, the model can effectively say
"check memory" with no arguments and code supplies the topic from context. This
is the mechanism that makes retrieval "unconscious": no tool choice, no tier
choice, no query required.

### De-tier the injected memory index

`BuildMemoryIndex` (`memory_recall.go:369-518`) is a second model-facing surface
that currently leaks tiers: each row renders `- [<table>] <summary> (recall: <id>)`
(`:505-510`) and the footer says "call `recall_memory(id)` or
`search_memories(query)`" (`:512-516`). Both must change so the abstraction is
applied consistently, not half-applied:

- **Rows drop the `[<table>]` tier prefix** → `- <summary> (recall: <id>)`. The
  content `category` facet (`preferences`, `graph`, …) is kept — it classifies
  content, not the storage tier.
- **Footer rewritten** to the unified verb, no tiers, no `search_memories`:
  scan the index and `recall_memory(id)`; if nothing matches, `recall_memory`
  with a topic; never fabricate.

This touches the injected-block **format only**. The injected-block *retrieval
and budget strategy* (the Part 2a work — what gets injected, the index budget)
is unchanged and remains out of scope.

### Fact-harvesting: decouple from the rendered output

The verifier/index fact harvester (`tool_facts.go`) currently **parses the tool's
output string** — `harvestRecallMemory` reads `source_table`/`key`/`value` from
the recall JSON; `harvestSearchMemories` parses the result array. That collides
head-on with this design: de-tiered, legible `Output` would break both, and
`harvestRecallMemory` depends on the very `source_table` we are hiding.

Resolution: **facts travel through `Result.Metadata`, not through `Output`.** The
output string is the model's view only; structured facts are a side-channel.

This rides existing machinery — no new plumbing:

- `Result.Metadata json.RawMessage` already exists (`tool.go:512`), and tools
  already use it for the proof system (`builtins.go`).
- `loop.go:2023` already persists `result.Metadata` onto the tool-result message
  via `AddToolResultWithMetadata`, and `llm.Message.Metadata` already carries it.

Changes:

- `recall_memory` populates `Result.Metadata` with a typed fact envelope
  (`{facts: [{subject, value, source}]}`, where `source` is the internal tier —
  this is the *one* place the tier is legitimately recorded, because it is
  machine-only and never shown to the model). `Output` carries the de-tiered
  legible text.
- `ExtractToolFacts` (`tool_facts.go:82`) passes `msg.Metadata` to the harvester
  (today it passes only `msg.Name, body`).
- `harvestRecallMemory` reads the envelope from metadata; `harvestSearchMemories`
  is deleted with the tool. A nil/absent envelope harvests nothing (conservative,
  unchanged contract).
- The fact envelope uses a distinct shape so it is not mis-parsed by the existing
  metadata consumers (`ParseInspectionProof`, `ParseArtifactProof`,
  `ReplayFingerprintForResult`), which return not-ok on non-matching JSON.

### File organization

`memory_recall.go` is currently 558 lines (over the ~500 soft cap) and holds both
tools. Removing `MemorySearchTool` and adding the `query` branch is roughly
line-neutral, but to stay cohesive and under the cap, the shared search routine
and renderer move to `internal/agent/tools/memory_search.go` (helpers, no tool
type). `recall_memory` and the recall-specific code stay in `memory_recall.go`.

## Tests (intent-encoding — Rule 9)

- `recall_memory(query)` for a **structured** fact (`semantic_memory` /
  `knowledge_facts`) returns the value **in the tiny preview itself** as plain
  text (e.g. `seat_pref = 14C`), no id-pull required; intent: the grounding-fact
  case answers in one round-trip.
- `recall_memory(query)` for a **prose** entry returns a discriminating snippet
  (not raw JSON) plus a pull-able id; intent: large prose stays small but
  reachable.
- `recall_memory` output contains **no tier/table name** (no `semantic_memory`,
  `episodic_memory`, etc.) and the parameter schema has **no `source_table`**;
  intent: tiering never leaks into the agent-facing surface (the abstraction
  principle, enforced — fails if a tier label or param is reintroduced).
- `BuildMemoryIndex` output contains **no `[<table>]` tier prefix** and its
  footer references only `recall_memory` (not `search_memories`); intent: the
  abstraction is applied to the injected index surface too, not half-applied.
- `recall_memory(bad_id, query)` falls back to search and finds the seeded value;
  intent: a dead-end id must never strand the model.
- `recall_memory(bad_id)` with no query returns the retry guidance; intent:
  honest dead-end only when there is genuinely nothing to search on.
- `recall_memory()` with empty args backfills the query from the last user
  message and searches; intent: retrieval works without the model stating a
  query.
- `recall_memory(id)` (precise, existing) still returns full content unchanged.
- Truthfulness guard still recognizes `recall_memory` evidence after the
  `search_memories` disjunct is removed.
- `search_memories` is no longer registered (assertion) and `recall_memory`
  remains in `memoryRecallFloor`.

## Verification & bookkeeping

- `go test ./internal/agent/... ./internal/pipeline/... ./internal/llm/... ./internal/core/... ./internal/daemon/...` green (broad — guards, loop, pipeline, eval all touched).
- `architext validate` passes.
- Update Release Truth `memory-grounding-loop-robustness` evidence.
- **Follow-up evidence (not a gate):** re-run the soak Arm B on the dev instance
  (`~/.roboticus-dev`) to confirm `seat_pref` (FP2) and `mentor` (FP3) now pass.

## Out of scope

- FP1 (loop nudge for think-only, zero-tool-call turns) — separate thread.
- Making memory tiers index-only (2b itself) — revisit once the recall loop is
  robust.
- The injected-block **retrieval and budget strategy** (Part 2a — what gets
  injected, the index budget). Only the injected index **format** (de-tiered
  rows + footer) is in scope; the strategy is untouched.
