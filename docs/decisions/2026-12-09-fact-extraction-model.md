# Fact extraction model

- Status: proposed (weights set; nothing is scored)
- Date: 2026-12-09
- Decided by: principal (Jonathan Machen, CTO)
- Related: `docs/design/dreaming-plan.md` (phase 1, decision A, findings F1 and F9), issue #32,
  `docs/decisions/2026-12-09-memory-search.md` (decision D, candidate C6)

## Question

Phase 1 adds fact extraction to idle curation: a model reads each finished episode and its
session messages, and writes typed facts (subject, predicate, object, source episode, speaker,
validity window). Which model does this work?

## Current state (evidence for every candidate)

- Memory does not store the facts the principal states. `IngestTurn` keeps them only in
  `session_messages`, which memory search does not read (F1).
- Recall on a copy of the live store, 117 cases in five sets, search C4: 68 hits at 2,048 tokens
  and 77 at 8,192 (baseline 67 and 77). Retiring the reply rows now lowers recall from 67 to 63,
  because those rows hold stated facts that no other row holds. Extraction must recover them first.
- `knowledge_facts` holds 1 row, and it is malformed. Its insert trigger already writes
  `subject relation object` into `memory_fts`, so the keyword leg finds a fact row. The vector leg
  needs an embedding for each fact row; the table has no embedding column.
- The chat model server has one slot. After a request under 4,000 tokens, 43% of the following chat
  prompts were processed again from the start, against 15% after a large request (F9, 339 requests,
  2026-12-09). A curation request on the chat slot can cost the next chat turn about 6 s.
- The host has 32 GiB of memory. The chat model (Qwen3.6-35B-A3B, Q4_K_XL) holds about 22 GiB.
  A dedicated extraction model runs next to it, so it must fit in what is left.

## Candidates

Every candidate below is already on the host; the bake-off downloads nothing.

| ID | Candidate | Summary |
|----|-----------|---------|
| C0 | No extraction (keep current) | The baseline. Facts stay in `session_messages` and in reply rows. |
| C1 | No model: index stated sentences | Each principal message is split into sentences and stored as a fact row with its speaker and episode, with no subject or predicate. A control: it shows how much of the gain comes from indexing the principal's words at all. |
| C2 | Chat model when idle | Qwen3.6-35B-A3B on the live chat slot, only when no turn runs. No extra memory. Costs chat cache reuse (F9). |
| C3 | Qwen3-30B-A3B-Instruct-2507, Q4_K_M, dedicated | 18.6 GB. Does not fit next to the chat model on this host. |
| C4 | Qwen2.5-7B-Instruct, Q4_K_M, dedicated | 4.7 GB. |
| C5 | Meta-Llama-3.1-8B-Instruct, Q4_K_M, dedicated | 4.9 GB. |
| C6 | Ministral-8B-Instruct-2410, Q4_K_M, dedicated | 4.9 GB. |
| C7 | gemma-2-9b-it, Q4_K_M, dedicated | 5.8 GB. |
| C8 | Qwen2.5-3B-Instruct, Q4_K_M, dedicated | 1.9 GB. |

## Criteria and weights

Set 2026-12-09. The principal asked for more weight on throughput. The added points came from recall (28 to 25), schema validity (8 to 6) and effort (3 to 2); throughput went from 9 to 15. Weights sum to 100.

| Criterion | Weight | How it is measured |
|-----------|--------|--------------------|
| Recall | 25 | Hits of the 117 live cases (five sets) at 2,048 and 8,192 tokens, on a store copy after the candidate's facts are written, with search C4. Also the recall fixture in CI. |
| Fact precision | 18 | Share of extracted facts that the principal stated and that are correct, in a labelled sample of 50 facts for each candidate. A fact from assistant prose, or one not in the source, is wrong. |
| Chat cache impact (F9) | 15 | Share of chat prompts processed again from the start after an extraction request, and the added prompt time. 0 for a dedicated model. |
| Resident memory | 10 | Added peak RSS with the chat model loaded. A candidate that does not fit next to the chat model scores 0. |
| Throughput | 15 | Episodes extracted per minute, and the time to extract the full store copy. |
| Schema validity | 6 | Share of model outputs that parse to the typed fact schema with no repair. |
| Fit with the plan | 9 | Speaker, validity window and relationship rows (F5) for phase 1; seed packs and source facts for phase 2. |
| Effort | 2 | Lines, new dependencies, new failure modes. |

## Scoring rules

As in `docs/decisions/2026-12-09-memory-search.md`: scores 0 to 5, weighted total = sum of
(score x weight) / 5. Measured criteria are scored against the best candidate. For cache impact,
memory and time, lower is better.

## Bake-off protocol

1. Build one extraction harness: one prompt and one JSON schema for every model candidate, so the
   bake-off compares models, not prompts. It reads a store copy, sends each finished episode with
   its session messages to an OpenAI-compatible endpoint, and writes the facts to
   `knowledge_facts` with an embedding from the instance embedder. It records every request and
   response (exact bytes), the parse result and the time.
2. Run each dedicated candidate (C3 to C8) on its own `llama-server`, on a scratch port, next to the
   chat model. Measure its RSS.
3. For each candidate, copy the live store, extract, and run `kopos memory recall-eval` for the five
   case sets at both budgets, with the built `kh` at the branch head. Record each run on the curve
   with the candidate's name.
4. Label 50 facts of each candidate, drawn at random, against the source messages.
5. Measure cache impact (C2 only): send extraction requests between replayed chat prompts and read
   the server's reused prompt tokens for the next chat prompt.
6. Fill the matrix, decide, and add the summary entry to `docs/architext/data/decisions.json`.

## Execution strategy depends on the host

The model is one choice; how it runs is another. The strategy is chosen from the resources of the
host, so extraction is as good as the host allows (principal, 2026-12-09). Extraction never runs
at the same time as chat inference: contention makes both slow and can fail both.

| Strategy | When | Cost |
|----------|------|------|
| Co-resident | The dedicated model fits in GPU memory next to the chat model. | Its memory, all the time. |
| Swap when idle | It does not fit. The chat model is unloaded while extraction runs, then loaded again. | The reload time, and a cold prompt cache for the next chat turn. |
| Chat model when idle (C2) | No dedicated model is better, or no memory is free. | Cache reuse of the next chat turn (F9). |

Measured on the evaluation host (32 GiB): with the chat model loaded, C4 and C5 failed with GPU
out of memory (`kIOGPUCommandBufferCallbackErrorOutOfMemory`), with no other load. So on this
host a dedicated candidate runs as "swap when idle", and the bake-off measures the swap cost. The
memory of each candidate alone is recorded, so the strategy can be chosen for other hosts.

## Open points before the run

1. C2 needs the chat model. A second copy does not fit in memory next to the live one. It is measured
   with the live instance stopped (principal, 2026-12-09).
2. C3 cannot run next to the chat model on this host. It is measured with the chat model stopped,
   and scores 0 on resident memory.
3. The vector leg reads only embedded rows. The harness embeds fact rows; the production design of
   that column is part of phase 1 item 2, not of this record.

## Matrix

Not scored.

## Decision

Not decided.
