# Memory search: keep, rebuild vector search, or add a new mechanism

- Status: closed 2026-12-17. Decided 2026-12-09 (C4 with its vector leg on C10) and built: the keyword and vector legs merged by reciprocal rank fusion (`memory.rrf_k`), and the DuckDB vector index `internal/db/vecstore`. Architext decision `memory-search-hybrid-duckdb-vectors` records it. `.github/workflows/release.yml` builds all five release targets with `CGO_ENABLED=1` so released binaries ship with the DuckDB vector index enabled. Unparked 2026-12-09: the principal accepted the live evidence (findings F10 to F12 in the dreaming plan) as proof that search is a dependency of the dreaming plan. A stored fact cannot be recalled by a question unless every word of the question is in its row, so better storage alone cannot move the recall curve.
- Date: 2026-12-09
- Decided by: principal (Jonathan Machen, CTO)
- Related: `docs/design/dreaming-plan.md` (finding F10, decision D), architext decisions `memory-retrieval-fts-only` (superseded) and `memory-search-hybrid-duckdb-vectors`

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
3. Run `roboticus memory recall-eval` for each candidate against the same copy of the live store, with
   the embedder running. Record each run in the curve file with the candidate's name.
4. Measure latency and model server load in the same runs.
5. Fill the matrix, decide, and add the summary entry to `docs/architext/data/decisions.json`.

## Scale test (2026-12-09)

The principal chose to run a scale test before building the C5, C8, C9 and C10 prototypes. The
test finds the corpus size at which the in-process candidates get too slow.

Method:

1. Copy the store. Grow the copy with `go run ./scripts/memscale` to 10, 100 and 1,000 times the
   real active episodes (314 rows, so 3,454, 31,714 and 314,314 rows).
2. Each synthetic row comes from two real episodes. The text is the first episode with 30% of its
   words taken from the second. The vector is 0.7 x the first vector + 0.3 x the second + noise,
   normalised. The creation time is random inside the real rows' time span.
3. Remove every expected answer of every case file from the synthetic text, so that a synthetic
   row cannot count as a hit.
4. Run all five case sets for C1 to C4 at each size, in one `recall-eval --leg` run per set.

The distractors are hard. A synthetic row has a mean cosine of 0.922 to its source episode. A real
episode has a mean cosine of 0.931 to its nearest real episode. The distractors also share the
real rows' time span, so freshness cannot separate them. This makes the recall figures below a
worst case. The latency figures do not depend on this choice.

At the measured growth rate (about 80 new episodes a day), 100x is about one year of use and
1,000x is about ten years.

p95 retrieval time per turn, plain set (the other sets agree within 25%):

| Rows | C1 | C2 | C3 | C4 | Process peak RSS |
|------|----|----|----|----|------------------|
| 314 (1x) | 17 ms | 15 ms | 18 ms | 20 ms | 58 MB |
| 3,454 (10x) | 16 ms | 20 ms | 36 ms | 40 ms | 68 MB |
| 31,714 (100x) | 29 ms | 61 ms | 216 ms | 259 ms | 116 MB |
| 314,314 (1,000x) | 127 ms | 542 ms | 2,103 ms | 2,502 ms | 507 MB |

Recall with these hard distractors, hits per set (plain 18, paraphrase 54, time 9, typo 18,
French 18):

| Rows | C2 | C3 | C4 |
|------|----|----|----|
| 1x | 11 / 25 / 4 / 10 / 6 | 11 / 31 / 5 / 10 / 7 | 12 / 31 / 5 / 11 / 8 |
| 10x | 9 / 20 / 3 / 6 / 4 | 8 / 21 / 3 / 7 / 3 | 8 / 23 / 2 / 7 / 4 |
| 100x | 7 / 16 / 3 / 6 / 4 | 5 / 17 / 2 / 3 / 3 | 9 / 21 / 2 / 5 / 3 |
| 1,000x | 6 / 16 / 3 / 6 / 4 | 5 / 15 / 1 / 3 / 2 | 9 / 21 / 2 / 6 / 4 |

Findings:

1. The cost of C3 and C4 grows linearly: about 6.6 µs for each stored row. Retrieval passes
   100 ms at about 13,000 rows (about five months of use) and 2 s at 314,000 rows.
2. The vector arithmetic is not the cost. An in-memory, parallel exact scan of 314,000 vectors of
   768 dimensions takes 30 ms p50 and 35 ms p95 on 10 cores, and holds 920 MB of float32 vectors
   (230 MB as int8). The cost is the read and decode of every vector blob from SQLite on each turn.
3. The keyword leg also grows. C2 with OR terms and bm25 takes 540 ms at 314,000 rows. This
   affects C2 and C4 and is a keyword engine cost, not a vector cost.
4. With hard distractors, C4 keeps the most recall at every size. C3 alone loses the most.
5. The recall loss is the same for exact search and for an index, because an ANN index cannot find
   more than exact search with the same vectors. So the store candidates (C5, C8, C9, C10) can only
   win on latency, memory and the keyword leg, not on recall.

Consequence for the protocol: the C5, C8, C9 and C10 prototypes are needed only if the in-process
fix (vectors held in memory or quantised, and a cheaper keyword leg) cannot keep C4 under the
latency limit at the corpus size the plan needs.

Target corpus (principal, 2026-12-09): one year of uncompressed memory, about 31,700 episodes
(100x). Older memory will lose density on a curve over time (later work in the dreaming plan), so
the corpus does not grow without limit. The latency limit is not set yet.

Profile of the C3 leg at 100x (Go benchmark, 20 runs each):

| Variant | Time per search |
|---------|-----------------|
| Current `VectorSearch` | 153 ms |
| Current, with `mmap_size` 1 GiB | 127 ms |
| Read the blobs only, no filter or arithmetic | 57 ms (35 ms with mmap) |
| Filter with an id set, not a subquery per row, with mmap | 80 ms |
| All vectors held in memory, parallel scan | 4 ms |

65% of the time is `pread` page reads in SQLite: every search reads about 100 MB of rows. Pragmas
and a better query save at most half of it. At the target corpus, a search that reads every vector
from the row store on every turn is the wrong design. The vectors must be held outside the row
store: in process memory (91 MB as float32 at 100x, 23 MB as int8), or in an existing vector index
(C5, C9, C10).

## Store prototypes (2026-12-09)

The principal chose existing vector stores over code of our own: prototypes of C5 and C10, measured
on the 100x copy. C9 was not built in this round. It needs a database service on every local
instance, and the two in-process stores answer the question first.

Method:

1. `go run ./scripts/searchproto/export` embeds the 117 recall cases with the engine's embedder and
   task prefix, and records the exact top 20 of the C3 leg (`db.VectorSearch`) with its time.
2. Each prototype is its own Go module under `scripts/searchproto/`, so its driver stays out of the
   engine's `go.mod`. It copies the rows the C3 leg may return (31,740 rows) into its store and
   answers the same query vectors: 2 warm-up searches, then the median of 5.
3. The top-20 overlap with exact search is the recall against C3. An overlap of 1.000 gives the same
   rows to the fuser, so the pipeline recall is the C4 recall at 100x.

| Variant | p50 | p95 | Top-20 overlap | Top-1 agrees | Store size | Peak RSS |
|---------|-----|-----|----------------|--------------|------------|----------|
| Current C3 leg (SQLite rows) | 151 ms | 153 ms | 1.000 | 1.000 | (row store) | |
| C5 sqlite-vec 0.1.6, vec0 float32, ncruces driver (WebAssembly) | 33 ms | 33 ms | 1.000 | 1.000 | 95 MB | 148 MB |
| C10 DuckDB 2.0.1, exact scan | 32 ms | 33 ms | 1.000 | 1.000 | 81 MB | 618 MB |
| C10 DuckDB HNSW, ef_search 64 (default) | 1.4 ms | 1.4 ms | 0.430 | 0.427 | 179 MB | |
| C10 DuckDB HNSW, ef_search 256 | 1.4 ms | 1.5 ms | 0.644 | 0.709 | | |
| C10 DuckDB HNSW, ef_search 1,024 | 2.1 ms | 2.3 ms | 0.812 | 0.846 | | |
| C10 DuckDB HNSW, ef_search 4,096 | 5.1 ms | 5.5 ms | 0.901 | 0.932 | | |

The peak RSS of C10 covers the exact and HNSW runs in one process.

Findings:

1. Both exact stores are 4.6 times faster than the current leg and return the same rows. sqlite-vec
   in `vec0` is also an exact scan; it is fast because it stores the vectors in compact chunks,
   apart from the rows.
2. The HNSW index is 25 to 100 times faster but loses recall against these distractors. Even at
   ef_search 4,096 it misses 10% of the exact top 20. At the target corpus an exact scan takes
   33 ms, so the index buys time that is not needed and costs recall.
3. C10 holds 4 times the memory of C5 for the same search.
4. C5 has packaging risk. The sqlite-vec bindings v0.1.6 require driver v0.17.1, which cannot load
   their WebAssembly build. Driver v0.19 or later works (v0.21.0 is measured, through a `replace`).
   The build also needs the WebAssembly threads feature on.
5. Both are a second store next to the SQLite rows, unless the engine moves its whole store to the
   ncruces driver (C5). Either way the vector store must follow memory state changes (demotion,
   dedup), which the row store does in SQL today.
6. Linear growth stays: an exact scan in either store reaches about 330 ms at 1,000x. The density
   curve over time, or an index then, keeps the corpus inside the budget.

## Matrix

Scored 2026-12-09 from the measurements above, by the scoring rules. C5 and C10 are scored as C4
with its vector leg in that store: their exact scans return the same top 20 as C3 (overlap 1.000),
so their recall, precision and robustness are those of C4. Measured criteria use the live store
copy (1x), as the criteria define; the one-year figures are in the evidence column.

| Criterion | Weight | C1 | C2 | C3 | C4 | C5 | C6 | C7 | C8 | C9 | C10 | Evidence |
|-----------|--------|----|----|----|----|----|----|----|----|----|-----|----------|
| Recall | 27 | 1 | 4 | 5 | 5 | 5 | n/m | 5 | n/m | n/m | 5 | Hits of 117 cases, five sets: C1 17, C2 56, C3 64, C4 67, C7 61. |
| Precision | 9 | 0 | 3 | 4 | 5 | 5 | n/m | 4 | n/m | n/m | 5 | Plain set, answer tokens / band tokens: C1 0.006, C2 0.065, C3 0.084, C4 0.095, C7 about 0.07. |
| Latency | 15 | 4 | 5 | 4 | 4 | 4 | n/m | 0 | n/m | n/m | 4 | p95 per turn, 1x: C1 17 ms, C2 15, C3 18, C4 20, C10 in C4 18, C7 2.3 to 4.4 s. One year: C4 on the row store 250 to 291 ms, C4 with C10 93 to 128 ms. |
| Model server load | 15 | 5 | 5 | 5 | 5 | 5 | n/m | 0 | n/m | n/m | 5 | C7 is the only candidate with a model call: one per turn, p50 1.8 to 2.2 s, about 120 tokens, on the single chat slot. The others call no model. |
| Local instance | 5 | 5 | 5 | 5 | 5 | 5 | n/m | 5 | 2 | 2 | 4 | C8 and C9 need a service on each instance. C10 is in process but needs cgo, adds about 70 MB to the binary and 30 to 50 MB of RSS at 1x. |
| Scale path | 9 | 3 | 3 | 2 | 2 | 3 | n/m | 2 | n/m | n/m | 4 | Judgment from the scale test. Row-store vector scan: 153 ms at one year. sqlite-vec 0.1.6: exact only, 33 ms. DuckDB: exact 33 ms, with an HNSW index ready when the corpus needs it. |
| Robustness | 9 | 1 | 4 | 5 | 5 | 5 | n/m | 5 | n/m | n/m | 5 | Absolute hits on the paraphrase, typo and French sets (90 cases): C1 14, C2 41, C3 48, C4 50, C7 46. Changed from the ratio to plain recall, which rewarded C1's near-zero base. |
| Effort | 2 | 5 | 5 | 4 | 4 | 2 | n/m | 3 | n/m | n/m | 3 | C5 needs another SQLite driver (a second driver or a full migration) pinned past its bindings. C10 is built: about 400 lines with tests. |
| Fit with the plan | 9 | 1 | 3 | 4 | 5 | 4 | n/m | 2 | n/m | n/m | 4 | The plan needs recall by meaning and by period, without model load per turn. |
| **Total** | 100 | 48 | 82 | 88 | 91 | 90 | n/m | 57 | n/m | n/m | 92 | Total = sum of weight x score / 5. |

Not measured (n/m):

- C6: the store copy holds one fact, and it is malformed. Typed facts come from phase 1 of the
  dreaming plan; C6 is measured then.
- C8: a separate vector service adds a process per instance and holds only the vector leg. C9 and
  C10 cover the same need, so it was not built.
- C9: it needs a database server on every local instance. The two in-process stores answered the
  scale question first, and the principal chose C10.

## Decision

C4 (keyword leg C2 and vector leg C3, merged by reciprocal rank fusion) is the memory search. Its
vector leg runs on C10: an exact cosine scan in an embedded DuckDB file next to the row store.
Chosen by the principal, 2026-12-09.

The row store stays SQLite and stays the source of truth. The DuckDB file is a derived index the
engine rebuilds from the row store, so this is not a storage change and needs no record of its own.

This supersedes architext decision `memory-retrieval-fts-only` (operator decision 9b,
2026-11-27), which removed the vector leg.

## Rationale

1. Recall: the keyword leg alone (C2) finds 56 of 117 cases; with the vector leg (C4) 67. Only the
   vector leg finds a fact asked in other words or in French.
2. C4 is the best or tied best on every case set and on precision, and calls no model. C7 found no
   more than C4 and adds about 2 s and a model slot to every turn.
3. At the target corpus (one year, about 31,700 episodes) the row-store vector scan is too slow:
   153 ms per search, most of it page reads. C10 returns the same rows in 32 ms, and C4 falls from
   250 to 291 ms to 93 to 128 ms per turn.
4. C10 and C5 tie on speed and recall. C10 has an HNSW index ready for a larger corpus and no
   driver pinning; C5 holds a quarter of the memory. The principal chose C10.

## Rejected candidates

- C1 (keep current): 17 of 117 cases.
- C2 alone: no recall by meaning; it stays as the keyword leg of C4.
- C3 alone: it misses rows a keyword finds (64 against 67).
- C5: the same speed and recall as C10, but its Go bindings cannot load their own build without a
  driver override, and it has no index for a larger corpus.
- C6: not rejected; measured when phase 1 extracts typed facts.
- C7: no recall gain over C4, about 2 s and one model call per turn.
- C8 and C9: a service on every local instance for no gain over an in-process store.
- HNSW in C10: at ef_search 4,096 it still misses 10% of the exact top 20 on near-duplicate memory.
  It stays unused until the corpus outgrows an exact scan.

## Consequences

- The engine imports DuckDB through cgo. A build without cgo compiles and runs the row-store
  vector leg: the same rows, slower. `.github/workflows/release.yml` builds all five release
  targets (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`) with
  `CGO_ENABLED=1` (native compilers on `ubuntu-latest`/`macos-latest`, and `aarch64-linux-gnu` /
  `mingw-w64` cross-compilers on `ubuntu-latest`) so released binaries run the DuckDB vector leg;
  `CGO_ENABLED=0` stays supported as a pure-Go fallback for fast cross-compile checks.
- One process holds the DuckDB file. A recall evaluation run next to a live daemon uses the
  row-store path, and its output says which backend answered each case (`vector_backend`).
- The tiers of one retrieval share one vector search per turn.
- The vector leg is exact. The keyword leg is now the larger cost at one year (45 to 82 ms); it is
  the next scale step, together with the density curve the plan adds to older memory.
- Superseded: architext decision `memory-retrieval-fts-only`.
