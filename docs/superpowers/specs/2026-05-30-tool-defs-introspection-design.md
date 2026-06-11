# Tool-defs introspection: catalog → on-demand schema hydration

**Date:** 2026-05-30
**Branch:** `c/v1.1.0-program`
**Status:** Design approved; pending implementation plan
**Origin:** 2026-05-29 production exercise, issue #1 (context-budget exhaustion). Realizes the unbuilt half of `project_capability_discovery_model` (catalog → on-demand fetch) for tools.

## Problem

Every ReAct iteration sends full JSON schemas for the per-turn selected tool set
(`AlwaysInclude` pinned + query-ranked top-K) in the `Tools:` array
(`internal/agent/context.go:831`). This is always-resident bulk (~1.7–2.1k tokens
observed in the production exercise) that competes with system prompt, memory, and
history for the context window. Two harms:

1. **Token pressure** — under a tight budget, resident tool schemas help squeeze
   memory/history out (the proximate cause chain behind prod issues #2/#3).
2. **Recall ceiling** — the query-ranked top-K is a relevance *guess*. A tool the
   turn actually needs but the ranker didn't pre-select is **not callable that
   turn**. This produced the prod "I don't have a calendar tool available" false
   capability-denial (#5) and incomplete multi-part answers (#6), even though the
   tool existed in the registry and dispatch resolves by name from the full
   registry (`internal/agent/loop.go:1871`).

Memory is already correctly architected as index-not-storage (`recall_memory`,
`search_memories`, `memoryIndex`); tools are the unrealized half of the same
"catalog → on-demand fetch" pattern.

## Goal

Make the resident tool surface a thin, embedder-ranked **catalog** plus a small
native head, and let the model pull full schemas on demand — removing both the
token bulk and the recall ceiling — **without** weakening native tool-calling
(args validated by the LLM API), which the codebase depends on for robustness on
weak local models.

Non-goals: changing `AlwaysInclude` membership; reworking memory; slimming the
system prompt; touching the other production-exercise issues (#4, #6 root causes).

## Architecture

The per-turn tool surface splits into three bands:

| Band | Contents | Form | Callable |
|------|----------|------|----------|
| **Resident-native** | `AlwaysInclude` (incl. `recall_memory`, `search_memories`, `get_memory_stats`) + new `request_tools` meta-tool | Full schemas in `Tools:` | Every turn |
| **Native head** | Top **`defaultNativeHead` = 5** embedder-ranked tail tools | Full schemas in `Tools:` | Every turn |
| **Catalog** | All remaining registered tools, embedder-ranked | Thin system block: `name — one-line description`, token-capped | Only after hydration |
| **Hydrated** | Tools the model pulled via `request_tools` this turn | Full schemas appended to `SelectedToolDefs()` | After hydration, native next iteration |

### New component: `RequestToolsTool`

- Location: `internal/agent/tools/request_tools.go`, `Risk() = RiskSafe`.
- Name: `request_tools`. Param: `{ "names": ["tool_a", "tool_b"] }`.
- Execute: for each name, exact identity lookup in the registry (`registry.Get`).
  - Found → append its `ToolDef` to `session.SelectedToolDefs()` (dedup against
    already-selected). Returns `"Loaded: tool_a. Call it directly now."`
  - Unknown → returns a guiding (non-error-fail-close) message listing the closest
    catalog entries **by embedder similarity** (reuse `RankTools` over the catalog
    descriptors), never string-distance.
  - Already-resident / already-loaded → no-op success ("already available").

Because `BuildRequest` re-reads `SelectedToolDefs()` each iteration
(`loop.go:1006`) and `toolAllowedForTurnSurface` (`loop.go:2331`) permits selected
tools, the next inference offers hydrated tools natively with no other plumbing.

### Memory-recall first-class invariant (hard floor)

`recall_memory`, `search_memories`, and `get_memory_stats` are **force-resident-native
every turn, independent of `AlwaysInclude` configuration**, and are never eligible
for the catalog/hydration band. This is stronger than "they're in AlwaysInclude
today" (which is operator-configurable and drift-reconciled) — memory recall must
be a first-class capability at all times and cannot silently degrade into a
discover-then-load tool. Encoded as a named set in the tool-search package and
asserted by test.

### Embedder-driven, no string matching

Catalog inclusion and ordering reuse the existing embedder ranker verbatim:
`SelectToolDefs` → `RankTools` → `cosineSimilarity(tool.Embedding, queryEmbedding)`
(`tool_search.go:232–237`), query embedded via `ec.EmbedSingle`. No keyword or
substring tool-matching is introduced anywhere — including the `request_tools`
"did you mean" path, which uses embedder similarity.

**Degradation (honest):** when the embedder is at the n-gram floor or unreachable
(`EmbeddingStatus` already surfaces this), the catalog still lists **all** tail
tools, so reachability never depends on ranking quality — only ordering precision
degrades, and the native head may be less apt. The model can always `request_tools`
any catalog tool by name. Reachability is invariant to embedder health; only
ranking precision is not.

## Data flow (per ReAct iteration)

```
stageToolPruning
  → AlwaysInclude + memory-recall floor (native)
  → embedder-ranked tail:
        top defaultNativeHead → native head
        remainder            → catalog block (names + one-liners, token-capped)
  ↓
BuildRequest
  Tools:  [resident-native + native head + request_tools + already-hydrated]
  system: [memoryIndex, tool catalog block]
  ↓
model needs a catalog tool → request_tools(["calendar_read"])
  ↓
RequestToolsTool → SelectedToolDefs += calendar_read schema
  ↓
next iteration → calendar_read offered natively → model calls it
```

## Edge cases & failure handling

- **Unknown name in `request_tools`** → guiding message with embedder-nearest
  catalog matches; never a hard fail-close.
- **Already-loaded / resident name** → no-op success, never an error.
- **Direct call to a non-hydrated catalog tool** → the LLM API will not normally
  offer it; safety net: `toolAllowedForTurnSurface` returns "call `request_tools`
  first" guidance rather than a hard failure.
- **Hydration iteration accounting** → a `request_tools` call must be exempt from
  duplicate-suppression / wasted-turn heuristics (it is a legitimate observe step).
  Verify against the existing suppression path in `loop.go`.
- **Catalog token cap** → catalog is capped (lowest-rank-first trim, CompactText
  style) so it can never itself overflow the window — the failure mode being fixed.
- **MaxTurns headroom** → hydration adds at most one observe step before the real
  tool call; confirm the default loop budget accommodates it.

## Testing (intent-encoding)

1. `request_tools` hydrates → tool appears in the next `BuildRequest` `Tools:` and
   is permitted by `toolAllowedForTurnSurface`.
2. Catalog excludes resident-native + native-head tools (no duplication) and
   includes the ranked remainder.
3. **Recall-ceiling regression** (prod #5): a turn whose needed tool falls outside
   the native head is reachable via hydration and callable next iteration.
4. **Memory-recall first-class invariant**: with `recall_memory` removed from
   configured `AlwaysInclude`, it is still resident-native and never catalog-only.
5. **Token win**: resident tool-token cost drops materially vs. the all-schemas
   baseline for a registry of realistic size.
6. **Embedder-ranked catalog soak** (real embedder, build-tag gated, not CI):
   catalog ordering surfaces the turn-relevant tools into the head/top of catalog;
   regression vs. n-gram floor documented.
7. **Degradation**: with the embedder forced to the n-gram floor, all tail tools
   remain present in the catalog (reachability preserved).

## Architext & release impact

Tool-surface assembly is a data-flow change touching the context-builder and
tool-search nodes and the model-inference flow. Update the relevant
`docs/architext/data/**` nodes and run `architext validate` before completion.
Record in Release Truth (`docs/architext/data/releases/v1-1-0.json`) per the
always-update directive. **Open scope question for the operator:** confirm whether
this lands in v1.1.0 (mid-release) or is staged for the next minor — it is a
meaningful architectural change to introduce during a release ceremony.

## Key paths

- `internal/agent/context.go` — `buildRequestFromMessages`, `toolTokCount` (539),
  `Tools:` assembly (831), `SetTools` (389).
- `internal/agent/tools/prune.go` / `tool_search.go` — `SelectToolDefs`,
  `RankTools`, `cosineSimilarity`, `AlwaysInclude`, `TopK`.
- `internal/agent/tools/introspection.go` — existing `introspect` surface.
- `internal/agent/loop.go` — per-iteration `BuildRequest` (1006), dispatch (1871),
  `toolAllowedForTurnSurface` (2331), duplicate suppression (~2325).
- `internal/pipeline/pipeline_run_stages.go` — `stageToolPruning` (1058),
  `stageMemoryRetrieval` (573).
- `internal/daemon/daemon_adapters.go` — `prunerAdapter`, `promptToolSurface`.
