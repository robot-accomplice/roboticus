# Dreaming Plan Handoff — 2026-12-16

**Context:** Work completed on 2026-12-16 between ~16:10 and ~17:15 CET while the primary Claude session was paused on its 5-hour usage limit (resetting at 18:50 CET). Both branches below are cleanly stacked on `feature/f6-outside-sources` (`cdadd1e3914cec355efc71653b7fa9b2ef78a6f5`), locally committed, verified green, and **not pushed** to `origin`.

---

## 1. Baseline Verification (`feature/f6-outside-sources` @ `cdadd1e3`)

- `architext validate` — **PASS**
- `go test ./internal/archfitness/... ./internal/db/... ./internal/db/vecstore/... ./internal/agent/memory/... ./internal/pipeline/... ./internal/session/...` — **PASS** (including F6 taint, `updated_at` retention & curation payload pruning, turn-start prompt correlation, and migration `212` fresh-store parity).

---

## 2. Local Branch 1: `perf/memory-latency-scalability` (`ba728d55`)

Addresses hot-path valueless latency and background consolidation scalability bottlenecks identified in the antagonistic architecture review:

- **S2 — Eliminated $O(N^2 \cdot D)$ clustering & unconditional hourly rebuilds:**
  - `internal/agent/memory/clustering.go`: Replaced per-insert `CentroidOf(c.vecs)` recomputation with a `float64` running sum (`O(D)` per insertion).
  - `internal/db/memory_clusters.go` & `internal/agent/memory/clustering_pass.go`: Added `Store.ClusteringNeedsRebuild(ctx)` delta-gating (in the persistence layer per `TestCalls_RawSQLOnlyInPersistenceLayer`) and `p.turnBusy()` yielding in `phaseClustering` (`internal/agent/memory/clustering_pass_test.go`).
- **L4 — Eliminated up to 1,050 redundant live embeddings/hour in `phaseContradictionDetection`:**
  - `internal/agent/memory/consolidation_phases_lifecycle.go`: Pre-filters candidate pairs with cheap deterministic `subjectSimilarity > 0.5` before issuing any embedding call, memoizes `TaskClustering` embeddings within the pass, and yields on `p.turnBusy()` (`internal/agent/memory/consolidation_contradiction_test.go`).
- **L2 — Removed synchronous SQLite writes & duplicate per-turn embeddings from the chat hot path:**
  - `internal/agent/memory/retrieval.go`: Replaced synchronous `markContacted` SQLite `UPDATE`s on the read path with an async, coalescing drain queue (`WaitContacted()` for deterministic sync; `internal/agent/memory/retrieval_contact_test.go`).
  - `internal/llm/embed_cache.go`, `internal/llm/embedding.go`, `internal/pipeline/pipeline_run.go`: Added turn-scoped `llm.WithEmbedCache(ctx)` deduplicating identical `(embedding_version, task, text)` `EmbedSingle` calls within a single turn (`internal/llm/embed_cache_test.go`).
- **L3 — Batched DuckDB deletes & proactive background vector index sync:**
  - `internal/db/vecstore/vecstore.go`: Batched `deleteGone` and `copyNew` replacement deletes (`IN (VALUES ...)` chunks of 200), skipped deletes on newly created `vec_%d` tables, and added `Index.Sync(ctx)` (`internal/db/vecstore/vecstore_test.go`).
  - `internal/agent/memory/consolidation.go`, `internal/agent/memory/consolidation_phases.go`, `internal/pipeline/memory_maintenance.go`, `internal/daemon/daemon.go`, `internal/daemon/daemon_init.go`, `internal/daemon/daemon_heartbeats.go`: Wired `SyncVectorIndex` to run proactively after `phaseEmbeddingBackfill`.

### Verification (`ba728d55`)
- `go test ./internal/archfitness/... ./internal/llm/... ./internal/db/vecstore/... ./internal/agent/memory/... ./internal/pipeline/... ./internal/daemon/...` — **PASS**
- `go test -race` on `TestRetriever_MarkContacted_AsyncDoesNotBlockReadPathAndPersists`, `TestWithEmbedCache_DeduplicatesIdenticalTaskAndTextWithinTurn`, and `./internal/db/vecstore/...` — **PASS**
- `CGO_ENABLED=0 go build ./...` & `CGO_ENABLED=0 go test ./internal/db/vecstore/...` — **PASS**
- `go vet` & `architext validate` — **PASS**

---

## 3. Local Branch 2: `feature/dashboard-memory-review-queue` (`5faf1431`)

Completes the **Phase 2 Gate before Phase 3 item 2** from `docs/design/dreaming-plan.md` (Dashboard Memory Review Queue UI + WS controls + external REST API):

- **Shared Seam & Timestamps:**
  - `internal/db/memory_review_repo.go` & `internal/agent/memory/review_queue.go`: Exposed `CreatedAt` and `DecidedAt` (epoch ms) on `MemoryReviewRow` and `ReviewCandidate`.
  - `internal/pipeline/memory_review.go`: Added canonical connector-agnostic seam (`ListMemoryReviewCandidates`, `ApproveMemoryReviewCandidate`, `RejectMemoryReviewCandidate`, `ErrMemoryReviewNotPending`) delegating to `memory.Manager`.
  - `internal/agent/memory/consolidation_review_queue.go`: Updated `ReviewNoticeText` to point operators to `Memory -> Review Queue in the dashboard` alongside `kopos memory review`.
- **First-Party Dashboard WS Controls (honoring `api-is-external-only`) & External REST API:**
  - `internal/api/ws.go`, `internal/api/ws_control_dispatch.go`, `internal/api/ws_control_memory_review.go`: Added `memory.review.list`, `memory.review.approve`, and `memory.review.reject` (`internal/api/ws_control_memory_review_test.go`).
  - `internal/api/routes/memory_review.go`, `internal/api/server_routes.go`: Added `GET /api/memory/review`, `POST /api/memory/review/{id}/approve`, and `POST /api/memory/review/{id}/reject` (`internal/api/routes/memory_review_test.go`).
- **Dashboard UI:**
  - `internal/api/dashboard/pages/memory.js`, `internal/api/dashboard/index.html`: Added the `Review Queue` tab on the Memory page with pending badge count, status filter pills (`Pending`, `Approved`, `Rejected`, `Expired`, `All`), source tool + layer/origin badges, full candidate text, optional inline rejection reason, and Approve/Reject actions over WS control.

### Verification (`5faf1431`)
- `go test ./internal/archfitness/... ./internal/api/... ./internal/agent/memory` — **PASS** (including dashboard modularity, REST-contract, route parity, WS control, and route tests).
- `go vet ./internal/db/... ./internal/agent/memory/... ./internal/pipeline/... ./internal/api/...` — **PASS**
- `architext validate` — **PASS**

---

## 4. Recommended Next Steps on Resume

1. Push & open PRs in order after `feature/f6-outside-sources` (`cdadd1e3`) merges to `develop`:
   - `perf/memory-latency-scalability` (`ba728d55`)
   - `feature/dashboard-memory-review-queue` (this branch)
2. Remaining Dreaming Plan milestones:
   - **Phase 2.4 (F8):** Benchmark `[compaction] use_digest` on a live store copy and measure prompt-cache impact.
   - **Phase 2.5 (S3 / Decision E):** Seed pack format bake-off (`docs/decisions/`) + `kopos seed check` / `lend` (previewed) / `withdraw`.
   - **Phase 3 (Inspiration & Agency S2):** Reflection pass -> `propose_only` agency proposals -> Scenario Questionnaire wizard (Decision C) -> `agency_decisions` feedback loop.
3. Remaining longer-term scalability items to track:
   - Non-cgo release builds still fall back to $O(N)$ Go `db.VectorSearch` (either ship `cgo` releases or add a pure-Go quantized in-memory vector slab).
   - FTS5 OR-query leg scaling (`45–82 ms` at 1 year / 31.7k rows) as F6/F5/F2 multiply active corpus size.
