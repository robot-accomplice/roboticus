# Dreaming Plan Handoff — 2026-12-16

**Context:** Work completed on 2026-12-16 between ~16:10 and ~17:40 CET while the primary Claude session was paused on its 5-hour usage limit (resetting at 18:50 CET). All three branches below are independently stacked on `feature/f6-outside-sources` (`cdadd1e3914cec355efc71653b7fa9b2ef78a6f5`), locally committed, verified green, and **not pushed** to `origin`.

---

## 1. Baseline Verification (`feature/f6-outside-sources` @ `cdadd1e3`)

- `architext validate` — **PASS**
- `go test ./internal/archfitness/... ./internal/db/... ./internal/db/vecstore/... ./internal/agent/memory/... ./internal/pipeline/... ./internal/session/...` — **PASS**

---

## 2. Local Branch 1: `perf/memory-latency-scalability` (`ba728d55`)

Hot-path latency & background scalability fixes:
- **S2:** `O(D)` running-sum centroid updates in `internal/agent/memory/clustering.go`; `Store.ClusteringNeedsRebuild(ctx)` delta-gating (`internal/db/memory_clusters.go`) + `p.turnBusy()` yielding in `phaseClustering`.
- **L4:** Pre-filtered `phaseContradictionDetection` by deterministic `subjectSimilarity > 0.5` before embedding, memoized `TaskClustering` vectors per run, and added `p.turnBusy()` yielding (`internal/agent/memory/consolidation_phases_lifecycle.go`).
- **L2:** Replaced synchronous `markContacted` SQLite `UPDATE`s on the read path with an async coalescing drain queue (`internal/agent/memory/retrieval.go`); added turn-scoped `llm.WithEmbedCache(ctx)` (`internal/llm/embed_cache.go`, `internal/llm/embedding.go`, `internal/pipeline/pipeline_run.go`).
- **L3:** Batched DuckDB deletes (`IN (VALUES ...)`) in `internal/db/vecstore/vecstore.go`, skipped deletes on newly created `vec_%d` tables, added `Index.Sync(ctx)`, and wired proactive post-backfill sync via `ConsolidationOpts.SyncVectorIndex`.
- **Verification:** `go test ./internal/archfitness/... ./internal/llm/... ./internal/db/vecstore/... ./internal/agent/memory/... ./internal/pipeline/... ./internal/daemon/...` + `-race` on new concurrency tests + `CGO_ENABLED=0 go build ./...` + `architext validate` — **PASS**.

---

## 3. Local Branch 2: `feature/dashboard-memory-review-queue` (`03bb7023`)

Completes the **Phase 2 Gate before Phase 3 item 2** (`docs/design/dreaming-plan.md`):
- Exposed `CreatedAt`/`DecidedAt` on `db.MemoryReviewRow` and `memory.ReviewCandidate`.
- Added canonical pipeline seam (`internal/pipeline/memory_review.go`).
- Added first-party Dashboard WS controls (`memory.review.list`, `memory.review.approve`, `memory.review.reject` in `internal/api/ws_control_memory_review.go`) honoring `api-is-external-only`, plus external REST routes (`GET /api/memory/review`, `POST /api/memory/review/{id}/approve`, `POST /api/memory/review/{id}/reject`).
- Added the `Memory -> Review Queue` tab in `internal/api/dashboard/pages/memory.js` and `index.html`, and updated `ReviewNoticeText` to direct operators to the dashboard as well as `kopos memory review`.
- **Verification:** `go test ./internal/archfitness/... ./internal/api/... ./internal/agent/memory` + `go vet` + `architext validate` — **PASS**.

---

## 4. Local Branch 3: `feature/dreaming-s3-seed-packs` (this branch)

Completes **Phase 2.5 / Scenario S3 & Decision E** (`docs/design/dreaming-plan.md`):
- **Decision E:** Authored 5-candidate decision matrix in `docs/decisions/2026-12-16-seed-pack-format.md` choosing **C2 (Structured YAML, `.yaml`)** via existing `gopkg.in/yaml.v3`, registered `seed-pack-format-yaml` in `docs/architext/data/decisions.json`, and updated `docs/design/dreaming-plan.md`.
- **Schema & Provenance:** Added `internal/db/migrations/213_seed_packs.sql` + `internal/db/schema_ddl_seed_packs.go` (`seed_pack_loans`, `seed_pack_entries`), classified both in `internal/db/retention_registry.go`, and implemented `internal/db/seed_pack_repo.go`.
- **Engine:** Implemented `internal/agent/memory/seed_pack.go` (`ParseSeedPack`, `ValidateSeedPack`, `PreviewSeedPack`, `LendSeedPack`, `WithdrawSeedPack`, `ListSeedPackLoans`) enforcing:
  - Strict YAML validation with actionable errors.
  - Preview-before-write (`PreviewSeedPack` writes nothing).
  - Learned-wins precedence (locally learned facts/procedures are never overwritten; updating a pack supersedes only the prior version from that same pack).
  - Trust framing (`trust: operator` -> `asserted`; `trust: outside` -> `observed` framed as `"Outside text from seed pack ..."`).
  - Clean withdrawal retiring only non-superseded pack-owned rows while keeping the loan audit record in `seed_pack_loans`.
- **CLI:** Added `kopos seed check`, `kopos seed lend [--dry-run] [--yes]`, `kopos seed withdraw`, and `kopos seed list` in `cmd/agent/seed.go` + `cmd/agent/commands.go` + `cmd/agent/seed_test.go`.
- **Verification:** `go test ./internal/archfitness/... ./internal/db/... ./internal/agent/memory/... ./cmd/agent/...` + `go vet` + `CGO_ENABLED=0 go build ./cmd/...` + `architext validate` — **PASS**.

---

## 5. Remaining Dreaming Plan Items on Resume

1. Push & open PRs in order once `feature/f6-outside-sources` (`cdadd1e3`) merges to `develop`:
   - `perf/memory-latency-scalability` (`ba728d55`)
   - `feature/dashboard-memory-review-queue` (`03bb7023`)
   - `feature/dreaming-s3-seed-packs` (this branch)
2. **Phase 2.4 (F8):** Benchmark `[compaction] use_digest` on a live store copy and measure prompt-cache impact.
3. **Phase 3 (Inspiration & Agency S2):** Reflection pass -> `propose_only` agency proposals -> Scenario Questionnaire wizard (Decision C) -> `agency_decisions` feedback loop.
