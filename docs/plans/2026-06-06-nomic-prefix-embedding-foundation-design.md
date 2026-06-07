# nomic task-prefix embedding foundation + durable calibration — Design

> **EPHEMERAL scratch — DO NOT COMMIT.** Durable record goes to
> `docs/architext/data/` (decision + rule). Mirrors the memory-recall workflow.

## Problem (from RCA)

The pending-action divergence guard soak (`TestPendingActionTopicDivergenceSoak`)
went RED during the v1.1.0 `final-release-gates` re-run. Root cause, proven by
logs + git topology:

- The ollama runtime auto-updated **0.24.0 → 0.30.6** between the floor
  calibration (`d7bfd3d5`, 2026-06-02, gate green at `5862ec20`, ollama 0.24.0
  per `~/.ollama/logs/app-5.log`) and now (0.30.6). ollama 0.24→0.30 changed
  nomic-embed-text inference, reorienting the vectors.
- Model GGUF digest unchanged (`0a109f422b47`) and **no diff** in
  `pending_action_divergence.go`, the soak corpus, or any embedder file across
  `5862ec20..HEAD`. Margins = f(code, weights, runtime); only the runtime
  changed. Two affirmation/continuation phrases crossed the `-0.02` floor
  (`"sounds good"` -0.0646, `"what is the weather there right now"` -0.1676).

Two pre-existing design fragilities amplified it:
1. roboticus embeds nomic-embed-text **with no task-instruction prefix**
   (`{"input": texts}`), which is out-of-distribution → razor-thin, runtime-
   sensitive cosine margins.
2. Guards use **absolute, runtime-tied cosine floors**.

This is an environmental regression (not a code regression, not from the memory
single-verb work) but a real user-facing one on the current runtime, so it
blocks the release.

## Goal

Embed nomic-embed-text in-distribution with its required task prefixes,
re-embed persisted vectors, pin/assert the runtime, and recalibrate every floor
against that pinned, prefixed baseline — eliminating the runtime-drift
regression class.

## Decisions (approved 2026-06-06)

- **Durability:** pin + assert the ollama runtime version (recommended).
- **Persisted vectors:** version-tag + lazy/backfill re-embed (recommended).
- **Floors stay absolute** (relative/anchor-based redesign is OUT of scope;
  noted as a future option).

## Design

### 1. Task-typed embedding API

Add an `EmbedTask` enum and thread it through `Embed`/`EmbedSingle`:
`EmbedSingle(ctx, text, task)`. The prefix is applied at the single lowest
point (`embedOpenAI` request build), keyed by task — no consumer hand-writes a
prefix string. The n-gram fallback ignores the task.

Prefix mapping (nomic-embed-text v1.5; format `"<task>: <text>"`):

| Consumer | EmbedTask → prefix |
|---|---|
| memory retrieval *query* (`memory/retrieval.go`), tool-prune query (`tools/prune.go`) | `search_query:` |
| stored memory docs (`memory/manager.go`, `memory/consolidation_phases.go`, `post_turn.go`), tool descriptors (`tools/registry.go`), ingest chunks (`agent/ingest.go`) | `search_document:` |
| semantic_classifier (`pipeline/semantic_classifier.go`), llm classifier (`llm/classifier.go`), memory manager_classify (`memory/manager_classify.go`) | `classification:` |
| pending-action divergence (`pipeline/pending_action_divergence.go`), consolidation dedup (`memory/consolidation_phases.go`), semantic cache (`llm/cache.go`) | `clustering:` |

Note: both sides of a comparison MUST use the same task for symmetric
similarity (divergence, dedup, classifier centroid-vs-text) so margins stay
comparable. Retrieval is the only asymmetric pair (query vs document).

### 2. Persisted-vector versioning

Introduce an `embedding_version` fingerprint string =
`model + prefix-scheme-id + runtime-version`. Add the column to `embeddings`
and `tool_embeddings`. Vectors whose stored version ≠ current are treated as
stale:
- **tool_embeddings**: already keyed by `(tool_name, description_hash)`; extend
  the staleness check to also require version match → re-embed on next use.
- **memory `embeddings`**: the existing consolidation backfill phase
  (`phaseEmbeddingBackfill`) re-embeds entries with missing/stale vectors.
- **Embedding cache keys** (`llm/cache.go`) incorporate task + version so
  prefixed/unprefixed/different-runtime vectors never collide.

This is self-healing and also covers all future recalibrations cleanly.

### 3. Runtime pin + assert

- Config gains an expected ollama runtime version (the calibration runtime).
- `models embedder-check` gate and daemon startup probe the live runtime
  version (`/api/version` or `ollama --version`) and **fail loud** on mismatch
  — this is the gate that just caught the drift.
- The calibration records the runtime it was derived against (in the floor
  comments and in the `embedding_version` fingerprint).

### 4. Recalibration (the careful part)

For each guard/classifier, against pinned ollama 0.30.6 with prefixes applied:
1. Re-run its soak/observation harness.
2. Observe the new margin distribution (affirmations vs shifts, in-category vs
   neutral).
3. Set the floor with an explicit, documented safety gap (as the current
   `-0.02` comment documents its derivation).

Floors to re-derive: pending-action (`PendingActionAffirmationFloor=-0.02`,
`PendingActionDivergenceMargin=0.04`), the 5 semantic_classifier category
`Threshold`s, `CompletionAssertionThreshold=0.03`, memory manager_classify
`threshold=0.3`, llm classifier per-set thresholds, the semantic-cache
similarity threshold. Each new value documents the runtime + prefix it was
derived against.

### 5. Verification

- All 4 embedder soaks green (including `TestPendingActionTopicDivergenceSoak`).
- Full `final-release-gates` sweep on the result.
- Architext decision (`embedding-task-prefix-foundation`) + rule
  (embedder runtime is a pinned, asserted invariant) + Release Truth update.

## Out of scope (separate future items)

- Relative/anchor-based guard decisions (drift-robust floors).
- Bundling/vendoring the ollama runtime.
- FP1 / 2b memory items (unrelated).

## Risk

Large, behavioral-correctness-critical change landing mid-release; recalibration
touches every guard. It is the correct root fix, not a patch. Recalibration
values are embedder-output-dependent and must be derived empirically against the
pinned runtime, not guessed.
