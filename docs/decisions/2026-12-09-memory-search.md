# Memory search: keep, rebuild vector search, or add a new mechanism

- Status: open (weights set 2026-12-09; no candidate is scored). Unparked 2026-12-09: the principal accepted the live evidence (findings F10 to F12 in the dreaming plan) as proof that search is a dependency of the dreaming plan. A stored fact cannot be recalled by a question unless every word of the question is in its row, so better storage alone cannot move the recall curve.
- Date: 2026-12-09
- Decided by: principal (Jonathan Machen, CTO)
- Related: `docs/design/dreaming-plan.md` (finding F10, decision D), architext decision `memory-retrieval-fts-only`

## Question

Memory recall from a natural question is close to zero. Which search mechanism, or which
combination, must memory retrieval use?

## Current state (evidence for every candidate)

- Search finds candidates in two ways. The keyword leg is FTS5, and `SanitizeFTSQuery` makes every
  word of the question a required term. The recency leg takes the 20 newest episodes. For episodes,
  the query embedding then reorders the candidates (cosine). No leg finds a row by meaning.
- A vector leg was never live. It was removed as dead code on 2026-11-27 (KOP-455 to KOP-457).
- Stored embeddings (live store copy, 2026-12-09): 312 episodic rows, 26 semantic rows and 202
  session messages, all 768 dimensions. Active rows: 179 episodic and 26 semantic. The corpus is
  hundreds of rows, not millions.
- The SQLite driver is `modernc.org/sqlite` (pure Go, no cgo). It cannot load a C extension.
- SQLite is not a fixed constraint (principal, 2026-12-09). It suits discrete local instances, and its advantages may shrink at scale. A candidate that needs another driver or another store is scored on its merits; if it wins, the storage change gets its own decision record.
- `knowledge_facts` holds 1 row. The graph tier and the HippoRAG prototype have almost nothing to
  traverse until the plan's fact extraction (phase 1) runs.
- Measured recall (copy of the live store, live retrieval settings, no embedder): 1 of 18 cases,
  and that one hit is the working state, which is the same for every question. The single word
  "Madeira" finds the stored facts; "Madeira hotel" and natural questions find nothing.

## Record age is part of pertinence

The age of a record is part of the context that decides whether it is pertinent (principal,
2026-12-09). Every candidate is measured with age in the ranking, not without it:

- A question with time in it ("earlier this week", "yesterday", "last time") must prefer records
  from that time.
- When two records disagree, the newer one must rank first unless the question asks about the
  past (for example, a corrected email address).
- A record whose validity has ended (a past trip, an expired arrangement) must rank below a current
  one, and must still be found when the question asks about the past.

Today age enters ranking in two places only: the episodic half-life decay, and a 0.8 factor for
rows older than 30 days that have no keyword hit (`reranker.go`). Questions with time in them are
not handled. Each candidate is combined with the same age handling, so the bake-off compares search,
not age handling; if age handling must change, it changes for every candidate.

## Candidates

The candidates are not all exclusive. A combination is a candidate when it is named here.

| ID | Candidate | Summary |
|----|-----------|---------|
| C1 | Keep current | FTS5 with every word required, recency leg, cosine reorder of episodic candidates. |
| C2 | Repair the keyword leg | Remove stop words, match any term (OR), rank by BM25, and add prefix match. The index already stems with the porter tokenizer (migration 069), so stemming is not part of C2. Still keyword-only. |
| C3 | Vector leg, exact | Cosine similarity of the query embedding against every stored embedding of the searched tiers, top k. No index: the corpus is small. |
| C4 | Hybrid: C2 + C3 | Both legs run; results are merged by reciprocal rank fusion, then the existing fuser and reranker apply. |
| C5 | Vector leg, ANN index | sqlite-vec (or a similar extension) for approximate nearest neighbours. Needs a cgo SQLite driver in place of modernc. |
| C6 | Structured fact lookup | Phase 1 extracts typed facts (subject, predicate, object). The question is mapped to entities and predicates and answered from the fact store and the graph (HippoRAG spreading activation for associations). |
| C7 | Model query expansion | A model rewrites the question into keywords and aliases before the keyword search ("where are we on holiday" becomes "trip, holiday, travel, destination, hotel"). |
| C8 | External vector database | A separate vector service (for example Qdrant or LanceDB) holds the embeddings. |
| C9 | PostgreSQL with pgvector | Memory moves to PostgreSQL; one query joins full-text search (tsvector) and vector search (pgvector index). Provider-neutral, and runs locally or as a managed database. |
| C10 | Embedded analytical store | An in-process store with built-in vector and full-text search (for example DuckDB with its vector extension, or LanceDB embedded) next to or in place of SQLite. |

## Criteria and weights

Weights sum to 100. Set 2026-12-09. The principal asked for more weight on latency and on model
server load, and for effort to weigh least. The added points came from recall (30 to 27) and one
point each from precision, robustness, fit and scale; effort went from 5 to 2.

| Criterion | Weight | How it is measured |
|-----------|--------|--------------------|
| Recall | 27 | Hits on the live recall cases (copy of the live store), the CI fixture, a paraphrase set (each live case asked three ways), and a time set (questions with time in them, contradicting records of different ages, ended records). |
| Precision | 9 | Share of band tokens that belong to an item that answers the case. From `retrieval.band`. |
| Latency | 15 | p95 retrieval time added per turn, on the live store copy. |
| Model server load (F9) | 15 | Requests sent to the single chat-model slot per turn, and their effect on prompt reuse. |
| Local instance | 5 | Runs for one discrete local instance with no extra service to operate. |
| Scale path | 9 | Has a path to many instances and larger corpora (concurrency, size, managed hosting) without a rewrite. |
| Robustness | 9 | Recall on paraphrases, typos and questions in another language, relative to plain questions. |
| Effort | 2 | Implementation and maintenance cost: lines, new dependencies, new failure modes. |
| Fit with the plan | 9 | Works with typed facts, seed packs, provenance and scope filters (dreaming plan phases 1 to 3). |

## Scoring rules

- Scores are 0 to 5. Weighted total = sum of (score x weight) / 5, out of 100.
- Measured criteria are scored against the best candidate: score = round(5 x value / best value).
  For latency and server load, lower is better: score = round(5 x best value / value).
- Effort, local and fit are scored from the implementation of the candidate, with the evidence
  named in the matrix.
- A candidate that is not built for the bake-off scores "not measured" on the measured criteria,
  and the record says why it was not built.

## Bake-off protocol

1. Build each candidate that can run in the engine process (C1 to C4, C6 at the scale phase 1
   allows, C7) as a retrieval leg behind one setting, on a branch. C5, C8, C9 and C10 change the
   store or add a service: build a prototype of each that loads a copy of the live memory and
   answers the same cases, so recall is measured for every candidate, not estimated.
2. Extend the live recall cases with the paraphrase set and the time set. Add time cases to the CI
   fixture: the same fact stated twice with different values on different days.
3. Run `kopos memory recall-eval` for each candidate against the same copy of the live store, with
   the embedder running. Record each run in the curve file with the candidate's name.
4. Measure latency and model server load in the same runs.
5. Fill the matrix, decide, and add the summary entry to `docs/architext/data/decisions.json`.

## Matrix

Not scored. The measurements wait for the bake-off.

| Criterion | Weight | C1 | C2 | C3 | C4 | C5 | C6 | C7 | C8 | C9 | C10 | Evidence |
|-----------|--------|----|----|----|----|----|----|----|----|----|-----|----------|
| Recall | 27 | | | | | | | | | | | |
| Precision | 9 | | | | | | | | | | | |
| Latency | 15 | | | | | | | | | | | |
| Model server load | 15 | | | | | | | | | | | |
| Local instance | 5 | | | | | | | | | | | |
| Scale path | 9 | | | | | | | | | | | |
| Robustness | 9 | | | | | | | | | | | |
| Effort | 2 | | | | | | | | | | | |
| Fit with the plan | 9 | | | | | | | | | | | |
| **Total** | 100 | | | | | | | | | | | |

## Decision

Not made.

## Rationale

Not written until the matrix is filled.

## Rejected candidates

None yet.

## Consequences

Not written until the decision is made.
