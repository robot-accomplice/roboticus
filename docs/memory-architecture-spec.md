# Memory Architecture Specification

> Authoritative reference for the Roboticus memory system.
> Updated for **v1.0.7** (explicit fusion stage, parity-led retrieval closures, typed verification evidence).
> Derived from exhaustive analysis of the Rust reference implementation (v0.11.4)
> and extended with the 13-layer agentic AI reference architecture.
>
> **Guiding principle**: Retrieve broadly, reason narrowly, act cautiously, learn continuously.
>
> **What changed since v1.0.5**:
> - The memory surface is now a **6-store system** (five persistent tiers + the
>   `knowledge_facts` graph store). Graph facts carry canonical subject/relation/object
>   triples distilled from ≥3 high-quality episodes via the write gate. See §2 and §7.
> - **HybridSearch (FTS5 BM25 + vector cosine)** is the primary read path across
>   semantic / procedural / relationship / workflow tiers. LIKE remains as a
>   documented safety net pending operator-driven retirement per M3.3 telemetry.
> - **Retrieval is per-call isolated**: intent classification travels via
>   `memory.WithIntents(ctx, ...)` as a context value (no shared mutable state on
>   `*Retriever`). See §7 "Concurrency contract".
> - **Verifier consumes a typed artifact** (`session.VerificationEvidence`)
>   attached by Stage 8.5, not rendered prompt markers. See §5 "Structured
>   evidence hand-off" and v1.0.6 audit finding P2-C.
> - **Pipeline is the single memory-assembly authority.** The daemon's
>   fallback `RetrieveDirectOnly` + `BuildMemoryIndex` path was removed; Stage
>   8.5 always populates the memory INDEX (recall handle) and conditionally
>   populates the memory CONTEXT (tiered evidence) per retrieval strategy.
> - **Episodic reflection is dual-surface by design.** `episodic_memory.content`
>   remains the compact human-readable summary, while `episodic_memory.content_json`
>   preserves structured turn-state for consolidation and future learning flows.
> - **Procedural reuse is outcome-aware.** Episode summaries now preserve
>   reusable outcome semantics for novel procedural experience — successes,
>   failures, and mixed results — so applied-learning retrieval can reuse what
>   worked and avoid what already failed without relying on free-text luck.
> - **Continuity lifecycle is artifact-owned.** Checkpoint save/load/prune flows
>   through `CheckpointRepository`, and post-turn reflection reads turn-owned
>   artifacts (`tool_calls`, `pipeline_traces`, `model_selection_events`) rather
>   than reconstructing durable state from summary text alone.
> - **Compatibility normalization is intentionally session-boundary scoped.**
>   Older callers that still set only rendered `MemoryContext` derive a typed
>   `VerificationEvidence` artifact at the session boundary; downstream
>   verifier/guard consumers stay on typed artifacts only.
> - **Fusion is now explicit.** Route weight, provenance, freshness,
>   authority, and corroboration are combined once in a dedicated fusion stage
>   before reranking. This keeps the retrieval-quality decision boundary
>   inspectable for RCA and future ML work.
> - **LLM reranking is now an explicit optional stage, not an implicit
>   heuristic hope.** When enabled, it runs after fusion and before context
>   assembly, uses the shared LLM service, and degrades cleanly to
>   deterministic score-based reranking.

---

## Table of Contents

1. [System Overview](#1-system-overview)
2. [Storage Layer](#2-storage-layer)
3. [Ingestion Pipeline](#3-ingestion-pipeline)
4. [Memory Curation Pipeline](#4-memory-curation-pipeline)
5. [Retrieval & Injection](#5-retrieval--injection)
6. [Agent Tools & API](#6-agent-tools--api)
7. [Agentic Retrieval Architecture (v1.0.5)](#7-agentic-retrieval-architecture)
8. [Known Design Gaps](#8-known-design-gaps)
9. [Go Port Gap Audit](#9-go-port-gap-audit)
10. [Beyond-Parity Improvements](#10-beyond-parity-improvements-go-only)

---

## 1. System Overview

### Architecture Diagram

```
                         USER MESSAGE
                              |
                     +--------v--------+
                     |    Pipeline     |
                     | (context_builder)|
                     +--------+--------+
                              |
              +---------------+---------------+
              |                               |
     +--------v--------+            +--------v--------+
     |   RETRIEVAL      |            |   INGESTION     |
     | (pre-inference)  |            | (post-turn,     |
     |                  |            |  background)    |
     +--------+---------+            +--------+--------+
              |                               |
    +---------+---------+           +---------+---------+
    |                   |           |                   |
    v                   v           v                   v
 [Direct Inject]   [Index Only]  [Tier Storage]   [Index + FTS]
 - Working Memory  - Episodic    - Classify turn   - auto_index()
 - Recent Activity - Semantic    - Store per-tier   - FTS triggers
                   - Procedural  - Embed chunks     - Embed content
                   - Relationship
                   - Obsidian

              MODEL CONTEXT WINDOW
    +------------------------------------+
    | System Prompt (personality, etc.)  |
    +------------------------------------+
    | [Working Memory]                   |  <-- direct inject
    | - goal: finish deployment          |
    | - context: debugging auth          |
    +------------------------------------+
    | [Recent Activity]                  |  <-- direct inject
    | - [14:32] (observation) user asked |
    | - [14:28] (action) ran health check|
    +------------------------------------+
    | [Memory Index -- recall/search]    |  <-- index only (query-aware)
    | - [example] USDC project (id: idx1)   |  <-- query-matched entries first
    | - [maintenance] Cleanup (id: idx2) |
    | - [entity] Jon trust=0.9 (id: idx3)|
    +------------------------------------+
    | Conversation History               |
    +------------------------------------+
```

### Core Principles

**Terminology note**: "store" and "tier" are used with intentionally
different meanings in this spec:
- **Store** = a distinct storage surface with its own table + schema
  (Working, Episodic, Semantic, Procedural, Relationship, Knowledge
  Facts = 6 stores total). Stores are the unit of data persistence.
- **Tier** = the retrieval router's classification of stores by role
  (direct-inject vs index-only vs graph-distilled). Used when talking
  about routing plans and budget allocation.

The runtime has 6 stores; the retrieval router groups them into 3
tier categories (direct-inject, indexed-tier, graph). Earlier drafts
of this spec used "tier" and "store" interchangeably — v1.0.6
consolidated the distinction.

1. **Memory = Index, Not Storage.** Only working memory and recent activity
   are injected directly. All other stores appear as compact index entries.
   The model calls the single polymorphic `recall_memory(memory_id?, query?)`
   verb on demand — an id fetches full content, a topic returns a ranked
   preview list. Tiering is internal and abstracted from the agent.
   Canonical knowledge facts are a special case: they're treated as
   authoritative evidence rows and surfaced with the `canonical=true`
   qualifier by the retrieval assembler.

1a. **Memory influences confidence triadically.** Retrieval output is not a
   universal proof gate. Memory may:
   - **contradict** the current conclusion (`-1`, confidence-lowering)
   - be **neutral** because it is absent, irrelevant, or the answer is
     derivable in-turn (`0`)
   - **reinforce** the current conclusion (`+1`, confidence-raising)

   Absence of memory hits does not by itself mean the answer lacks required
   support. This matters especially for arithmetic, current runtime
   inspection, direct code reasoning, and other mutable/derivable results that
   should not be expected to pre-exist in long-term memory.

2. **Six-Store Memory System (v1.0.6).** Five persistent tiers (Working,
   Episodic, Semantic, Procedural, Relationship) plus a distilled knowledge
   store (Knowledge Facts, v1.0.6):
   - **Working** (session-scoped scratchpad; active goals, decisions, observations)
   - **Episodic** (event log / long-term experiences; verbatim episode rows)
   - **Semantic** (facts / knowledge chunks; FTS5 + vector indexed)
   - **Procedural** (tool usage statistics; latency, success rate, last-seen)
   - **Relationship** (entity trust tracking; interaction counts + trust scores)
   - **Knowledge Facts (graph store, v1.0.6)** (`knowledge_facts` table; canonical
     subject/relation/object triples distilled from ≥3 independent high-quality
     episodes via the write gate. Anecdote-hijacking guarded: low-quality or
     failed episodes are ignored entirely. Writes flow through `UpsertFact` with
     the canonical support counter; reads expose these as `canonical=true`
     evidence rows in the retrieval surface — the verifier's
     `HasCanonicalEvidence` flag is sourced from here, not from substring
     matching on the word "canonical" in rendered text.)

3. **Background Ingestion.** Turn processing happens asynchronously after the
   response is sent. Ingestion failures are degraded silently -- they never
   block the response path.

4. **Continuous Memory Curation.** A heartbeat runs memory curation phases:
   derivable cleanup, index hygiene, embedding backfill, Obsidian hygiene,
   consolidation, governance, confidence/importance decay, pruning, and orphan
   cleanup. `Consolidation` is a sub-phase name for deduplication, promotion,
   and distillation; it is not the umbrella term.

---

## 2. Storage Layer

### 2.1 Table Schema

#### working_memory (session-scoped scratchpad)
```sql
CREATE TABLE working_memory (
    id          TEXT PRIMARY KEY,
    session_id  TEXT NOT NULL,
    entry_type  TEXT NOT NULL CHECK(entry_type IN
                  ('goal','note','turn_summary','decision','observation','fact')),
    content     TEXT NOT NULL,
    importance  INTEGER NOT NULL DEFAULT 5,
    created_at  TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX idx_working_memory_session ON working_memory(session_id);
```
- No `memory_state` column. Lifetime tied to session.
- Orphan cleanup deletes rows whose session is no longer active.

#### episodic_memory (event log / long-term experiences)
```sql
CREATE TABLE episodic_memory (
    id            TEXT PRIMARY KEY,
    classification TEXT NOT NULL,
    content       TEXT NOT NULL,
    content_json  TEXT,
    importance    INTEGER NOT NULL DEFAULT 5,
    owner_id      TEXT,
    memory_state  TEXT NOT NULL DEFAULT 'active',
    state_reason  TEXT,
    created_at    TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX idx_episodic_importance ON episodic_memory(importance DESC, created_at DESC);
```
- Has `memory_state` + `state_reason` for lifecycle management.
- FTS5 trigger-backed (INSERT + DELETE triggers).
- `content` is the compact human-readable episode summary.
- `content_json` is the structured `EpisodeSummary` payload used by
  consolidation and other machine consumers; downstream stages should prefer it
  over reparsing `content`.

#### semantic_memory (facts / key-value knowledge)
```sql
CREATE TABLE semantic_memory (
    id            TEXT PRIMARY KEY,
    category      TEXT NOT NULL,
    key           TEXT NOT NULL,
    value         TEXT NOT NULL,
    confidence    REAL NOT NULL DEFAULT 0.8,
    memory_state  TEXT NOT NULL DEFAULT 'active',
    state_reason  TEXT,
    created_at    TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at    TEXT NOT NULL DEFAULT (datetime('now')),
    UNIQUE(category, key)
);
```
- Has `memory_state` + `state_reason`.
- Upserts on `(category, key)` conflict.

#### procedural_memory (tool execution statistics)
```sql
CREATE TABLE procedural_memory (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    steps         TEXT NOT NULL,
    success_count INTEGER NOT NULL DEFAULT 0,
    failure_count INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at    TEXT NOT NULL DEFAULT (datetime('now'))
);
```
- No `memory_state`. Lifecycle via success/failure ratios.

#### relationship_memory (entity trust tracking)
```sql
CREATE TABLE relationship_memory (
    id                  TEXT PRIMARY KEY,
    entity_id           TEXT NOT NULL UNIQUE,
    entity_name         TEXT,
    trust_score         REAL NOT NULL DEFAULT 0.5,
    interaction_summary TEXT,
    interaction_count   INTEGER NOT NULL DEFAULT 1,
    last_interaction    TEXT,
    created_at          TEXT NOT NULL DEFAULT (datetime('now'))
);
```
- No `memory_state`. Upserts on `entity_id` conflict.

#### memory_index (lightweight summary pointers)
```sql
CREATE TABLE memory_index (
    id            TEXT PRIMARY KEY,
    summary       TEXT NOT NULL,
    source_table  TEXT NOT NULL,
    source_id     TEXT NOT NULL,
    category      TEXT,
    last_verified TEXT,
    confidence    REAL NOT NULL DEFAULT 0.8,  -- Go: 0.8 (Rust: 1.0)
    created_at    TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX idx_memory_index_source ON memory_index(source_table, source_id);
CREATE INDEX idx_memory_index_confidence ON memory_index(confidence DESC);
```
- ID format: `idx-{source_table}-{first 12 chars of source_id}`
- Uses **full** table names: `episodic_memory`, `semantic_memory`, etc.
- Go beyond-parity: default confidence 0.8 (was 1.0) for organic differentiation.

#### memory_fts (FTS5 virtual table)
```sql
CREATE VIRTUAL TABLE memory_fts USING fts5(
    content, category, source_table, source_id
);
```
- Uses **short** table names: `episodic`, `semantic`, `working`
- **NAME MISMATCH**: `memory_fts.source_table` != `memory_index.source_table`

#### embeddings (vector storage)
```sql
CREATE TABLE embeddings (
    id              TEXT PRIMARY KEY,
    source_table    TEXT NOT NULL,
    source_id       TEXT NOT NULL,
    content_preview TEXT NOT NULL,
    embedding_blob  BLOB,
    dimensions      INTEGER NOT NULL DEFAULT 0,
    created_at      TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX idx_embeddings_source ON embeddings(source_table, source_id);
```
- Stores f32 vectors as little-endian BLOBs.
- Read by the vector leg of memory search (C4, docs/decisions/2026-12-09-memory-search.md).
  The leg searches a copy of these vectors in `memory-vectors.duckdb` (internal/db/vecstore) and
  reads this table directly (`db.VectorSearch`) when the copy cannot open. This table stays the
  source of truth.

#### memory_scope (scope tags)
```sql
CREATE TABLE memory_scope (
    memory_layer  TEXT NOT NULL,   -- one of the six memory tables
    memory_row_id TEXT NOT NULL,
    scope_kind    TEXT NOT NULL,
    scope_id      TEXT NOT NULL,
    created_at    TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (memory_layer, memory_row_id, scope_kind, scope_id)
);
```
- Migration 101. A side table, so one row can carry many scopes (for example
  `project:p`, `issue:i` and `person:x`) and the six memory tables stay unchanged.
- `scope_kind` and `scope_id` are free text. The engine gives no kind a meaning. An app
  defines its kinds: a project manager uses `project`, `issue` and `person`. An executive
  assistant uses `principal` as a hard privacy boundary.
- Tag rows with `db.MemoryScopeRepository` (`TagMemoryScope`, `UntagMemoryScope`,
  `ListMemoryScopes`). Add constraints to a retrieval call with `memory.WithScopes`.
- A row with no tags is unscoped. It is visible when no constraint is set.
- The retention registry lists `memory_scope`, and one delete trigger per memory table
  removes the tags of a deleted row.


### 2.2 FTS5 Triggers

Multiple SQL triggers maintain FTS across the memory stores (see `internal/db/schema_ddl.go` + migrations 038/048); the pre-v1.0.2 "only two triggers on episodic_memory" state below is retained for history:

```sql
CREATE TRIGGER episodic_ai AFTER INSERT ON episodic_memory BEGIN
    INSERT INTO memory_fts(content, category, source_table, source_id)
    VALUES (new.content, new.classification, 'episodic', new.id);
END;

CREATE TRIGGER episodic_ad AFTER DELETE ON episodic_memory BEGIN
    DELETE FROM memory_fts WHERE source_table = 'episodic' AND source_id = old.id;
END;
```

- ~~No UPDATE trigger~~ (RESOLVED v1.0.2, migration 038 `episodic_memory_fts_au`): episodic FTS stays current on content change.
- **No triggers for semantic/working**: FTS is maintained by application code
  in `store_working()` and `store_semantic()` (DELETE + INSERT in transaction).
- **No FTS for procedural/relationship/learned_skills**: These tiers use
  LIKE fallback in `fts_search()`.

Scope tags have their own delete triggers (migration 101). Each memory table has an
`<table>_scope_ad` AFTER DELETE trigger that deletes the row's `memory_scope` rows in the same
statement. Phase 7 sweeps any tags left by a delete that skipped the triggers (see 4.1).

### 2.3 Table Name Inconsistency

| Context | episodic | semantic | working |
|---------|----------|----------|---------|
| memory_fts.source_table | `'episodic'` | `'semantic'` | `'working'` |
| memory_index.source_table | `'episodic_memory'` | `'semantic_memory'` | N/A |

This mismatch means JOINs between memory_fts and memory_index require
normalization (Rust has `normalizeTableName()`).

### 2.4 Memory States

Only `episodic_memory` and `semantic_memory` have `memory_state`:

| State | Description |
|-------|-------------|
| `active` | Default. Eligible for retrieval and indexing. |
| `stale` | Superseded or deduplicated. Excluded from retrieval. |
| `migrated` | Promoted to another tier. `state_reason` has target. |
| `inactive` | Referenced in filters but rarely set explicitly. |

No CHECK constraint -- any string accepted.

---

## 3. Ingestion Pipeline

### 3.1 Flow Diagram

```
Turn completes (response sent to user)
         |
         v  (background tokio::spawn)
    post_turn_ingest()
         |
    +----v----+
    | classify |  -> ToolUse / Financial / Social / Creative / Reasoning
    +---------+
         |
    +----v----+----+----+----+----+
    |    |    |    |    |    |    |
    v    v    v    v    v    v    v
  Work  Rel  Epi  Sem  Proc FTS  Embed
  Mem   Mem  Mem  Mem  Mem  Sync  Gen
   |    |    |    |    |    |     |
   +----+----+----+----+----+----+
                  |
             auto_index()
          (upsert memory_index)
```

### 3.2 Classification Rules

| Turn Type | Condition |
|-----------|-----------|
| `ToolUse` | `tool_results` non-empty (highest priority) |
| `Financial` | >= 2 financial keywords in user message |
| `Social` | Social keywords in combined text |
| `Creative` | Creative keywords in combined text |
| `Reasoning` | Default fallback |

### 3.3 Per-Tier Storage Rules

| Tier | When Stored | Content | Importance |
|------|-------------|---------|------------|
| Working | Always | Assistant response (truncated 200 chars) | 3 |
| Relationship | If session has peer scope | Trust by turn type (Social=0.8, Financial=0.75, other=0.65) | N/A |
| Episodic | ToolUse or Financial only | Non-derivable tool results (200 chars) or financial summary | 7-8 |
| Semantic | Reasoning/Creative + response >100 chars | Session-keyed summary, confidence=0.6 | N/A |
| Procedural | ToolUse only | Increment success/failure count per tool | N/A |

### 3.4 Derivable Tool Exclusion

These tools' outputs are NOT stored in episodic memory because they can be
re-queried:

```
list_directory, get_runtime_context, get_wallet_balance, read_file,
bash, search_files, glob_files, get_memory_stats, get_channel_health,
get_subagent_status, introspect, echo, recall_memory, cron
```

### 3.5 Auto-Indexing

Every `store_*` call triggers `auto_index() -> upsert_index_entry()`:
- Summary: first 150 chars of content
- Confidence: 0.8 (Go beyond-parity; Rust uses 1.0)
- ID: `idx-{source_table}-{source_id[:12]}`

---

## 4. Memory Curation Pipeline

Memory Curation is the umbrella lifecycle that keeps stored memory useful after
turns complete. See [Ubiquitous Language](ubiquitous-language.md) for the
authoritative term boundary. Legacy API/CLI paths still use `consolidate` for
compatibility, but operator-facing prose should call this Memory Curation.

### 4.1 Curation Phases

```
  memory curation heartbeat
        |
        v
  Phase 0: Derivable cleanup (mark old tool outputs stale)
  Phase 1: Index hygiene (backfill missing memory_index entries)
  Phase 1b: Embedding backfill
  Phase 2: Obsidian hygiene (decay stale vault index rows, remove deleted)
  Phase 3: Memory consolidation [GATED ON QUIESCENCE]
            - Jaccard similarity >= 0.85
            - Never crosses tiers
            - Never merges rows with different scope sets
            - Losers: stale (if has state) or tombstone confidence=-1.0
            - Episodic promotion (groups form only inside one scope set; the new row copies it)
            - Episode and relation distillation
  Phase 4: Memory governance [GATED ON QUIESCENCE]
            - Contradiction and supersession detection
            - Tier-native index sync
            - Stale source -> confidence = 0.0
            - High-failure procedural (>80%) -> confidence = 0.1
            - Learned skills -> confidence = priority/100.0
  Phase 5: Confidence and importance decay [GATED ON QUIESCENCE]
            - factor = 0.995 (0.5% exponential)
            - Only entries with confidence > 0.1
            - ~596 days from 1.0 to prune threshold
  Phase 6: Prune low confidence [GATED ON QUIESCENCE]
            - Threshold: 0.05
            - Preserves tombstones (confidence < 0) and system sentinels
  Phase 7: Orphan cleanup [GATED ON QUIESCENCE]
            - Index entries with no source row
            - Working memory for inactive sessions
            - Orphaned embeddings
            - Orphaned FTS entries
            - Orphaned scope tags (rows in memory_scope whose memory row is gone)
```

### 4.2 Quiescence Detection

```sql
SELECT COUNT(*) FROM sessions
WHERE status = 'active' AND updated_at > datetime('now', '-5 seconds')
```

Mutating curation phases are gated on quiescence. The system must not promote,
distill, supersede, decay, prune, or delete memory while active turns are in
flight. Safe read-only inspection may run while active; any write to memory or
derived memory surfaces waits for quiescence or an explicit forced maintenance
operation.

### 4.3 Confidence Lifecycle

```
                          upsert_index_entry()
                               conf = 0.8 (Go) / 1.0 (Rust)
                                   |
                      +------------+------------+
                      |                         |
                 actively recalled          not recalled
                      |                         |
               recall_memory()             0.5%/day decay
               conf += 0.1 (Go)                |
               conf = 1.0 (Rust)           conf ~= 0.05
               last_verified = now              |
                                           Phase 6 prune
                                                |
                                            DELETED

  Special cases:
    stale source -> conf = 0.0 (Phase 4)
    dedup loser -> conf = -1.0 (tombstone, never pruned)
    high-failure procedural -> conf = 0.1
```

---

## 5. Retrieval & Injection

### 5.1 The Two-Stage Pattern

**Stage 1 (Proactive)**: At inference time, inject directly:
- Working Memory (session-scoped)
- Recent Activity (last 2 hours of episodic)
- Memory Index (top 20 entries, query-aware in Go)

**Stage 2 (On-Demand)**: Model calls the single `recall_memory` verb —
`recall_memory(memory_id)` to fetch full content, or `recall_memory(query)` to
get a ranked preview list — from the memory store. Tier labels are never shown.

### 5.2 What the Model Sees

```
[Working Memory]
- context: Debugging auth flow for USDC integration
- goal: Fix the middleware timeout issue

[Recent Activity]
- [14:32] (observation) User asked about deployment status
- [14:28] (action) Ran health check on production

[Memory Index -- call recall_memory(id) for full detail, or recall_memory(topic) to search]
- [example] Six months keeping the porch light on... (recall: 4a5ed6d7)
- Example Promotion Bot Initiative Report (recall: idx-obsidian-Projects/Pal)
- USDC hosting for ClawDBots... (recall: idx-semantic_memory-28c50e05)
- Workspace cleanup performed (recall: idx-episodic_memory-ep001)
- [entity] Jon trust=0.9 (recall: idx-relationship_me-rel003)
```

Index rows show an optional category facet (e.g. `[example]`, `[entity]`) but
never the source tier/table — tiering is internal. See ADR
`memory-single-recall-verb` and rule `memory-tiering-internal`.

### 5.3 Memory Index Selection (Go: query-aware)

```
BuildMemoryIndex(ctx, store, 20, userQuery)

When query is present:
  Slots 1-7:  LIKE match on memory_index.summary + toolNoiseFilter()
              FTS5 MATCH on memory_fts -> JOIN memory_index + toolNoiseFilter()
  Slots 8-20: Tier-priority top-N (Rust parity)
              ORDER BY tier_priority, confidence DESC, created_at DESC

When query is empty:
  All 20 slots: Tier-priority top-N (Rust parity)
```

### 5.4 Tool Noise Filter

Applied to both query-aware and static index selection:
```sql
AND NOT (summary LIKE 'Executed %: {%' AND summary LIKE '%[]%')
AND NOT (summary LIKE 'Executed %: error:%')
AND NOT (summary LIKE 'Used tool %: Error:%')
AND NOT (summary LIKE 'bash: %')
AND NOT (summary LIKE 'get_runtime_context:%')
-- ... (see toolNoiseFilter() in memory_recall.go)
```

### 5.5 Hybrid Search (Internal Only -- NOT Tool-Exposed)

Used during retrieval for metrics/observability, NOT injected into context:

```
hybrid_score = fts_rank_score * (1 - hybrid_weight)    [FTS results]
             + cosine_similarity * hybrid_weight         [vector results]
```

Default `hybrid_weight = 0.5`. FTS query sanitization: strip non-alphanumeric,
take first 12 tokens, wrap each in quotes, join with OR.

### 5.6 Temporal Decay Re-Ranking

Applied to episodic results only:
```
decay_factor = max(0.5^(age_days / half_life_days), 0.05)
adjusted_similarity = original_similarity * decay_factor
```

Default half-life: 7 days.

| Age | Decay Factor | 0.8 similarity becomes |
|-----|-------------|----------------------|
| 0d  | 1.0         | 0.80                 |
| 7d  | 0.5         | 0.40                 |
| 14d | 0.25        | 0.20                 |
| 30d | 0.055       | 0.044                |
| 180d| 0.05 (floor)| 0.04                 |

### 5.6a Scope Constraints: Filter and Boost

A retrieval call can carry scope constraints on its context (`memory.WithScopes`). With no
constraint, retrieval is unchanged. A constraint has one of two modes.

| Mode | Effect | Use |
|------|--------|-----|
| `ScopeFilter` | Hard AND. A row that lacks the scope is excluded. An unscoped row is excluded too. | Privacy boundary (`principal:a`) |
| `ScopeBoost` | Soft preference. A row with the scope scores higher. No row is removed. | Relevance (`project:x`) |

**Filter.** The filter is an `EXISTS` fragment on `memory_scope` for each constraint, joined
with AND. It applies inside every retrieval path: working memory, episodic, semantic,
procedural, relationship and knowledge-fact tiers, the FTS path, the vector path, the ANN path,
and the `recall_memory` tool. The vector path post-filters ANN hits and
over-fetches by a fixed factor, so a narrow filter can lower recall. It cannot return a row
that fails the filter.

**Fail closed.** A filter never widens when something goes wrong. If the scope lookup fails, the
path returns no rows. If a layer has no scope support, the filter fragment is `AND 0`. No
fallback runs the query without the filter.

**Boost.** One batched lookup reads the scope tags of the fused candidates. The score of a
candidate is multiplied by `FusionConfig.ScopeBoostMultiplier` (default 1.25) once for each boost
constraint it carries. The list is then re-sorted. A candidate that has no row identity
(procedural and working lines) is counted as unresolved and not boosted. If the lookup fails,
nothing is boosted and the failure is traced.

**Instrumentation.** `RetrievalMetrics` records `ScopeFilters`, `ScopeBoosts`,
`ScopeBoostTouched`. The retrieval trace carries the matching
`retrieval.scope.*` keys.

**Consolidation.** Curation keeps the boundary (see 4.1). It never merges rows with different
scope sets. It promotes episodes into a semantic row only when all sources share one scope set,
and the new row gets that set. It sweeps orphaned tags.

### 5.7 Token Budget Allocation

| Tier | % of Total | At L2 (16K tokens) |
|------|-----------|-------------------|
| Working | 30% | 4,800 |
| Episodic | 25% | 4,000 |
| Semantic | 20% | 3,200 |
| Procedural | 15% | 2,400 |
| Relationship | 10% | 1,600 |

Ambient recency gets 1/3 of episodic budget.

---

## 6. Agent Tools & API

### 6.1 Agent Tools

| Tool | Parameters | What it Does | Notes |
|------|-----------|-------------|--------|
| `recall_memory` | `memory_id?: string`, `query?: string`, `limit?: int` | Single polymorphic recall verb. `memory_id` fetches full de-tiered content (reinforces confidence +0.1); `query` runs FTS5 + LIKE across all tiers and returns a ranked, de-tiered preview list (each row carries a recall id); an id-miss with a query falls back to topic search; empty args backfill the query from the last user message. Facts travel to the verifier via `Result.Metadata`, not the rendered output. | Collapsed from `recall_memory` + `search_memories` (ADR `memory-single-recall-verb`). Tiering internal (rule `memory-tiering-internal`). |

### 6.4 OpenAI-Compatible Tool Call Serialization

Assistant messages with tool_calls must serialize `content` as an explicit
empty string `""`, not omit the field (Go's `omitempty` behavior). Tool result
messages must include `tool_call_id`, `content`, and `name`.

This is enforced in `marshalOpenAICompatibleWithMessages()` via explicit message construction
(not struct serialization), ensuring providers can correlate tool results
back to the originating tool call.

**File**: `internal/llm/client_formats.go`
| `get_memory_stats` | none | Returns 6-store memory counts + live health snapshot. | Go beyond-parity |
| `get_runtime_context` | none | Includes hippocampus table listing. | Rust parity |

### 6.2 API Routes

| Method | Path | Function |
|--------|------|----------|
| GET | `/api/memory/working` | All working memory |
| GET | `/api/memory/working/{session_id}` | Session working memory |
| GET | `/api/memory/episodic` | Episodic memory (with limit) |
| GET | `/api/memory/semantic` | All semantic memory |
| GET | `/api/memory/semantic/categories` | List semantic categories |
| GET | `/api/memory/semantic/{category}` | Category-filtered semantic |
| GET | `/api/memory/search?q=<text>` | FTS5 + LIKE fallback search |
| GET | `/api/memory/health` | Retrieval analytics |
| POST | `/api/memory/consolidate` | Trigger memory curation through the legacy consolidate path |

### 6.3 CLI Commands

```bash
roboticus memory working --session <id>
roboticus memory episodic --limit 50
roboticus memory semantic --session <category>
roboticus memory search --query "example"
roboticus memory consolidate
roboticus memory reindex
roboticus memory review [--all]
roboticus memory review approve <id>
roboticus memory review reject <id> --reason "<text>"
```

### 6.4 Candidates Held for Review (KOP-311)

Semantic and procedural memory are recalled into every later session. Mail, calendar, web pages,
Slack reads and MCP results can carry an instruction. So a candidate made from that text does not
go to those stores. It goes to `memory_review_queue` with status `pending`, and recall never reads
that table.

1. The agent loop marks each successful tool result that an outside author wrote
   (`llm.Message.OutsideAuthor`, from `tools.TaintsTurn`).
2. Turn ingestion marks the episodic rows made from those results
   (`episodic_untrusted_source`) and tags the turn summary `untrusted:<tool>`.
   The scratchpad tool adds the same tag to an entry written in such a turn.
3. These paths hold their candidate instead of writing it:
   - a reasoning reply in a marked turn (`turn_knowledge`);
   - a session summary built from a tagged entry (`session_summary`);
   - a consolidation group with a marked member (`consolidation`);
   - a finding distilled from a tagged scratchpad entry (`distillation`).
4. Workflow promotion keeps the step names and leaves out the error line of an outside tool.

`roboticus memory review approve` writes the candidate to the store it was held from. `reject` keeps
it out. Both record who decided and when. The queue keeps the authority-audit retention window.

---

## 7. Agentic Retrieval Architecture

> Added in v1.0.5. Replaces the previous "query all tiers with fixed budgets"
> approach with intent-driven, multi-layer retrieval.

### Design Principles

- **Semantic memory** answers: "What is true?"
- **Episodic memory** answers: "What happened before?"
- **Procedural memory** answers: "How do I do this?"
- **Relationship memory** answers: "Who interacts with whom, and how strongly?"
- **Graph facts** answer: "What explicitly depends on what?"
- **Working memory** answers: "What am I doing right now?" (NOT searched — direct injection)

### Retrieval Pipeline (v1.0.6)

```
Query → Decompose (compound → subgoals)
      → Route (intent-driven tier selection)
      → Retrieve (per-tier: BM25 + vector hybrid, mode-aware by tier, relationship evidence with age/provenance, graph facts with typed relations and traversal-aware chains)
      → Rerank (discard weak, boost authority, detect collapse)
      → Assemble (evidence + freshness risks + gaps + contradictions)
      → Working State (direct injection, not searched)
      → LLM Reasoning
      → Verify (unsupported certainty / stale-currentness / contradictions / coverage / unsupported answered subgoals)
```

### Components

| Layer | File | Purpose |
|-------|------|---------|
| Decomposer | `decomposer.go` | Splits compound queries into subgoals |
| Router | `router.go` | Selects tiers + modes based on intent/keywords |
| Retriever | `retrieval_episodic.go`, `retrieval_tiers.go`, `retrieval_path.go`, `retrieval_path_telemetry.go` | Per-tier retrieval with HybridSearch-first semantic/procedural/relationship/workflow paths, per-tier path attribution, and telemetry-gated LIKE retirement support |
| Reranker | `reranker.go` | Evidence filter: authority, recency, collapse |
| Assembler | `context_assembly.go` | Structured output: evidence + freshness risks + gaps + contradictions + provenance |
| Reflection | `reflection.go` | Post-turn episode summaries |
| Persistence | `working_persistence.go` | Working memory across restarts |
| Graph Facts | `043_knowledge_facts.sql`, `manager.go`, `retrieval_tiers.go`, `graph.go`, `consolidation_distillation.go` | Persisted typed relations extracted from semantic knowledge and enriched episode distillation, surfaced as first-class evidence and traversable graph structure |

### Current Behavioral Notes

- Router intent signals are now propagated from production daemon retrieval into memory routing.
- Semantic evidence retains source identity, source label, canonical status, and authority score through reranking and context assembly.
- Relationship evidence now retains source identity, relationship summary, trust-derived score, and age through retrieval and assembly.
- Graph facts are now persisted in `knowledge_facts` with `subject` / `relation` / `object`, source provenance, confidence, and freshness metadata.
- Semantic ingestion now extracts typed facts such as `depends_on`, `owned_by`, `uses`, `blocks`, `causes`, and `version_of` into the graph-fact store.
- Semantic / procedural / relationship / workflow retrieval are now HybridSearch-first; residual `LIKE` paths remain only as telemetry-gated safety nets.
- Retrieval tier methods emit `retrieval.path.<tier>` annotations (`fts`, `vector`, `hybrid`, `like_fallback`, `empty`) through a per-call tracer carried on `context.Context`, so concurrent calls stay isolated without retriever-global state.
- Graph retrieval can now synthesize explicit path evidence between named entities and reverse dependency chains for impact / blast-radius queries.
- Enriched episode distillation now promotes recurring canonical `(subject, relation, object)` triples into `knowledge_facts` via the same canonical write gate used by direct graph ingestion.
- Context assembly surfaces explicit freshness risks when supporting evidence is stale instead of leaving recency buried in scores.
- The verifier pass is deleted. It was a post-response revision gate that read the
  assembled context, checked answered subgoals for explicit support, and could fire a
  second inference on an already-complete answer. It cost that round trip on every turn
  it fired. Unsupported certainty and missed subgoal coverage are now prompt-shaping
  concerns, addressed before the model answers rather than after. Mentions of the
  verifier elsewhere in this document describe how typed evidence reaches its consumers,
  which still holds for the consumers that remain.

### Working Memory Lifecycle

- **Shutdown**: persist all active entries with `persisted_at` timestamp
- **Startup**: vet entries (discard stale >24h, low importance ≤3, turn_summaries)
- **Consolidation**: entries surviving multiple cycles promote to episodic memory
- **Outcome-aware distillation**: recurring reusable procedural outcomes from
  `episode_summary` artifacts may promote into reusable procedural knowledge,
  preserving whether the pattern represented a success, a failure, or a mixed
  result instead of flattening everything into generic positive learnings
- Not a retrieval tier — always injected directly into prompt as active state
- Working memory is the short-term conversational/action frame. It is injected
  as active context even when the turn envelope keeps semantic/episodic
  retrieval disabled for a lightweight first pass.
- The hippocampus/memory index is the mapping surface for discoverable
  long-term memory. Semantic and episodic stores are hydrated through retrieval
  or tools when the active frame is insufficient, contradictory, or explicitly
  asks for historical enrichment; they are not bulk prompt context by default.

### Reflection Layering (trailing system overlay)

TOTOF and continuation artifacts are a **tighter action-request lens layered on
top of conversation memory**, never a replacement for it. They exist to anchor
tool-calling decisions on canonical observed results, prevent the loop from
dead-ending in blank or canned output, and provide a complete self-improving
cycle that knows when to finalize and when to continue.

Layering rules (architectural invariants, enforced by tests):

1. The brief is rendered via `TOTOF.Render()` /
   `ContinuationArtifact.Render()` and injected as a **trailing system note**
   at the END of the LLM request — after full `session.Messages()`.
2. The full conversation history is preserved verbatim in the request. No
   prior user/assistant/tool turn is dropped during reflect or continuation.
2a. Pipeline-prepared active memory and memory index remain injected as system
   notes in the same request. Preserving chat history is not sufficient if
   `MemoryContext()` or `MemoryIndex()` are silently discarded.
3. The brief is the LAST message in the request so it remains the model's
   most recent contextual instruction (the "given everything above, here is
   the canonical reflection brief" verdict).
4. No synthetic user TASK message is created. The real user turn already
   lives in `session.Messages()` and the brief's TASK section is just text.
5. Reflection-mode "tools disabled" and continuation-mode "execute only as
   far as the named remaining work" semantics live inside the instruction
   text and stay unchanged.
6. The `synthesizeFromToolResults` empty-response fallback in the agent loop
   stays. Blank or canned output remains architecturally prohibited.
7. Control sentinels (`CONTINUE_EXECUTION`) are line-anchored in detection
   and scrubbed at every assistant-message-persist site so they never reach
   operator-facing chat.

The `ContextBuilder.BuildRequestWithTrailingSystemOverlay` API is the single
seam responsible for layering reflect/continuation briefs on top of full
session history. Reflection callers do not construct synthetic message lists.

---

## 8. Known Design Gaps

These exist in the **Rust reference implementation**. Items marked FIXED have
been addressed in the Go port as beyond-parity improvements.

### 7.1 ~~No Topic-Based Memory Search Tool~~ FIXED (Go beyond-parity)

The `memory_search` tool name appeared in the Rust speculative predictor but
was never implemented. The agent could only recall memories by ID.

**Go fix**: `search_memories(query)` tool in `internal/agent/tools/memory_recall.go`.
FTS5 MATCH + LIKE fallback across all tiers.

### 7.2 ~~Index Is Not Query-Aware~~ FIXED (Go beyond-parity)

Rust's `top_entries()` returns the same 20 entries regardless of query.

**Go fix**: `BuildMemoryIndex()` accepts an optional query. When present, runs
LIKE on summaries + FTS5 MATCH to fill the first 1/3 of slots with
query-matched entries; remaining slots use tier-priority ordering.

### 7.3 ~~Confidence Inflation~~ FIXED (Go beyond-parity)

Rust starts all entries at 1.0 and recall resets to 1.0.

**Go fix**: Default 0.8, recall reinforces +0.1 (capped at 1.0). Creates
organic differentiation over time.

### 7.4 ~~FTS Coverage Gaps~~ FIXED (Go v1.0.6)

All memory-backed stores now have FTS coverage: episodic, semantic, working
(pre-existing), procedural and relationship (added in v1.0.2 via migration 037),
plus `knowledge_facts` (added in v1.0.6 via migration 043). Migration 048
completed the missing trigger surface so INSERT/UPDATE/DELETE synchronization
now holds across the FTS-covered tiers used by HybridSearch-first retrieval.

### 7.5 No UPDATE Trigger on Episodic FTS (RESOLVED — migration 038)

If episodic content is updated, the FTS entry becomes stale.

### 7.6 ~~Table Name Mismatch~~ FIXED (Go v1.0.2)

Migration 037 normalizes all existing `memory_fts` and `memory_index` rows to
full table names. Triggers recreated with full names. `normalizeTableName()`
retained for legacy data safety. JOIN simplified to direct match.

### 7.7 Episodic-to-Semantic Promotion (OPEN)

Consolidation doc comments mention promotion but Phase 4 is actually
tier-native index sync, not promotion.

### 7.8 Telemetry-Gated LIKE Retirement (OPEN, operator-driven)

HybridSearch-first retrieval is shipped for semantic, procedural,
relationship, and workflow tiers, but residual `LIKE` blocks remain as safety
nets until production trace telemetry shows they are dormant enough to retire
per tier. `AggregateRetrievalPaths()` is the operator-facing gate.

---

## 9. Go Port Gap Audit

### 8.1 All Fixes Applied (2026-04-11 / 2026-04-12)

| Issue | Status | Files Changed |
|-------|--------|---------------|
| FTS5 MATCH not used in episodic retrieval | FIXED | `internal/agent/memory/retrieval.go` |
| Full memory dump injected (should be index-only) | FIXED | `internal/daemon/daemon.go`, `internal/agent/memory/retrieval.go` |
| Anti-confabulation behavioral contract | FIXED | `internal/agent/prompt.go` |
| Memory index polluted with tool output noise | FIXED | `internal/agent/tools/memory_recall.go` |
| SanitizeFTSQuery exported for reuse | FIXED | `internal/db/hybrid_search.go` |
| `search_memories` tool (beyond-parity) | FIXED | `internal/agent/tools/memory_recall.go`, `internal/daemon/daemon.go` |
| Query-aware memory index (beyond-parity) | FIXED | `internal/agent/tools/memory_recall.go`, `internal/daemon/daemon.go` |
| Confidence normalization (beyond-parity) | FIXED | `internal/agent/tools/memory_recall.go`, `internal/db/schema.go` |
| OpenAI tool_call_id serialization | FIXED | `internal/llm/client_formats.go` |
| FTS trigger completeness + backfill (M3.1) | FIXED | `internal/db/migrations/048_fts_trigger_completeness.sql`, `internal/db/fts_trigger_completeness_test.go` |
| HybridSearch-first retrieval + per-tier path telemetry (M3.2) | FIXED | `internal/agent/memory/retrieval_tiers.go`, `internal/agent/memory/retrieval_path.go`, `internal/agent/memory/workflow.go` |
| Relational distillation into `knowledge_facts` (M8) | FIXED | `internal/agent/memory/reflection.go`, `internal/agent/memory/consolidation_distillation.go` |

v1.0.7 clarification: the broader structured distillation surface is now
explicitly part of the memory architecture, not accidental drift. Recurring
high-quality `episode_summary` artifacts may promote:

- `semantic_memory:episode_learning`
- `semantic_memory:fix_pattern`
- `semantic_memory:learned_fact`
- canonical `knowledge_facts` relations

Each promotion path remains bounded by distinct support thresholds, quality
gating, canonical-vocabulary enforcement where applicable, and idempotent
writes.
| Telemetry-backed dormancy aggregator for LIKE retirement (M3.3) | FIXED | `internal/agent/memory/retrieval_path_telemetry.go` |

### 8.2 Remaining Gaps

| Priority | Gap | Notes |
|----------|-----|-------|
| **P1** | Model tool-calling reliability | `gemma4` doesn't reliably call `search_memories` -- addressed by IntentMemoryRecall baselining (router escalates) |
| **P2** | Telemetry-backed LIKE retirement still requires operator observation | `AggregateRetrievalPaths` shipped; tier-by-tier deletion is intentionally gated on production traces |
| ~~P1~~ | ~~FTS table name mismatch~~ | **CLOSED v1.0.2** -- migration 037 normalizes to full names |
| **P2** | Episodic-to-semantic promotion | Consolidation Phase 4 |
| ~~P2~~ | ~~No FTS for procedural/relationship~~ | **CLOSED v1.0.2** -- triggers added |
| ~~P2~~ | ~~Auto-indexing in ingest path~~ | **CLOSED v1.0.2** -- autoIndex() after every store_* |
| ~~P3~~ | No UPDATE trigger on episodic FTS (RESOLVED, migration 038) | — |

### 8.3 Testing Results (2026-04-12)

**Framework verification**:
- `GET /api/memory/search?q=example` returns 21 results with real Example/USDC content
- Query-aware index surfaces Example entries when query contains "example"
- `search_memories` tool correctly queries FTS5 + LIKE fallback
- Kimi K2 successfully completed a 10-turn ReAct loop with tool calls (after
  serialization fix), acknowledged Example USD by name from memory index
- `gemma4` (local Ollama) has weak tool selection — confabulates instead of
  calling `search_memories`. This is a model capability issue, not framework.

**Regression test suite (15 new tests)**:
- `TestMemorySearchTool_*` (7 tests): search tool FTS, LIKE fallback, confidence
- `TestBuildMemoryIndex_*` (3 tests): query-aware, noise filter, instructions
- `TestRetrieveDirectOnly_*` (3 tests): two-stage injection isolation
- `TestRetrieveEpisodic_FTSUnionStrategy` (1 test): old memories found via FTS
- `TestMarshalOpenAI_*` (2 tests): tool_call_id serialization
- Full suite: 24 packages, all passing, zero regressions

---

## 10. Beyond-Parity Improvements (Go-Only)

These improvements exist in the Go port but NOT in the Rust reference.

### 9.1 Topic recall via `recall_memory(query)`

Topic search is the `query` mode of the single polymorphic `recall_memory` verb
(it was originally a separate `search_memories` tool, since collapsed — see ADR
`memory-single-recall-verb`). FTS5 + LIKE fallback search across all memory
tiers returns a ranked, **de-tiered** preview list; each row carries a recall id
for a follow-up `recall_memory(memory_id)` fetch. Source tier never appears in
the output.

```
Parameters: { memory_id?: string, query?: string, limit?: int }
Topic (query) strategy:
  1. FTS5 MATCH on memory_fts (episodic, semantic, working)
  2. LIKE fallback on knowledge_facts (subject, relation, object)
  3. LIKE fallback on relationship_memory (entity_name, interaction_summary)
  4. LIKE fallback on procedural_memory (name, steps)
Confidence reinforce: +0.1 per hit (capped at 1.0)
Facts for the verifier travel via Result.Metadata, not the rendered output.
```

### 9.2 Query-Aware Memory Index

`BuildMemoryIndex(ctx, store, 20, userQuery)` -- the injected index is no
longer static. When a query is present:

```
Slot allocation: limit/3 for query-matched, remaining for tier-priority
Strategy 1: LIKE on memory_index.summary (catches all tiers including obsidian)
Strategy 2: FTS5 MATCH on memory_fts -> JOIN memory_index (catches content matches)
Both strategies apply toolNoiseFilter() to exclude tool-output noise.
Deduplication: seen map by entry ID.
```

### 9.3 Confidence Normalization

```
Initial confidence: 0.8 (was 1.0)
Recall reinforcement: MIN(1.0, confidence + 0.1) (was: confidence = 1.0)
Search reinforcement: MIN(1.0, confidence + 0.1)
```

This creates organic differentiation: frequently-recalled memories climb
toward 1.0 while rarely-used ones drift toward pruning via decay.

### 9.4 Embedder task prefixes + runtime pinning (foundation)

`nomic-embed-text` v1.5 is trained to require a task-instruction prefix. Every
embedding request is therefore tagged with an `EmbedTask` and prefixed at the
single embed seam:

| Task | Prefix | Consumers |
|------|--------|-----------|
| `search_query` | `search_query:` | memory retrieval query, tool-search query |
| `search_document` | `search_document:` | stored memory docs, tool descriptors, ingest chunks |
| `classification` | `classification:` | guard semantic classifier, llm classifier, memory classify, pending-action divergence (reuses the classifier centroids) |
| `clustering` | `clustering:` | dedup similarity |

Embedding raw text (no prefix) is out-of-distribution and produces razor-thin,
runtime-sensitive cosine margins. On 2026-06-06 an ollama auto-update
(0.24→0.30) shifted those margins past a calibrated guard floor — a silent
behavioral regression (ADR `embedding-task-prefix-foundation`). Mitigations:

- **Runtime pin + assert.** The bundled `llama.cpp` embedder is pinned by the
  GGUF content hash folded into `embedding_version`. `memory.expected_embedder_runtime`
  remains an optional non-bundled local provider pin for the legacy Ollama path;
  `models embedder-check` probes `/api/version` and **fail loud** on drift only
  outside the bundled sidecar path (rule `embedder-runtime-pinned-invariant`).
- **Versioned vectors.** Stored vectors carry an `embedding_version` fingerprint
  (`model | prefix-scheme | runtime`); a change marks them stale and the
  consolidation backfill re-embeds them in place rather than mixing
  incompatible vectors.
- **Recalibration.** Behavioral floors (e.g. `PendingActionAffirmationFloor`)
  are derived from the observed cluster gap under the pinned, prefixed embedder
  and document the runtime they were derived against.

---

*Document generated 2026-04-12. Source: exhaustive analysis of the Rust reference implementation v0.11.4 + Go port implementation. Embedder foundation (§9.4) added 2026-06-06.*
