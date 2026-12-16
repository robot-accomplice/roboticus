# Dreaming Plan Handoff — 2026-12-16

**Context:** Work completed on 2026-12-16 between ~16:10 and ~18:15 CET while the primary Claude session was paused on its 5-hour usage limit (resetting at 18:50 CET). All four branches below are independently stacked on `feature/f6-outside-sources` (`cdadd1e3914cec355efc71653b7fa9b2ef78a6f5`), locally verified green, pushed to `origin`, and opened as PRs.

---

## 1. Baseline Verification (`feature/f6-outside-sources` @ `cdadd1e3`)

- `architext validate` — **PASS**
- `go test ./internal/archfitness/... ./internal/db/... ./internal/db/vecstore/... ./internal/agent/memory/... ./internal/pipeline/... ./internal/session/...` — **PASS**

---

## 2. Branch 1: `perf/memory-latency-scalability` (`ba728d55`)

Hot-path latency & background scalability fixes:
- **S2:** `O(D)` running-sum centroid updates (`internal/agent/memory/clustering.go`), `Store.ClusteringNeedsRebuild(ctx)` delta-gating (`internal/db/memory_clusters.go`), and `p.turnBusy()` yielding in `phaseClustering`.
- **L4:** Pre-filtered `phaseContradictionDetection` by deterministic `subjectSimilarity > 0.5` before embedding, memoized `TaskClustering` vectors per run, and added `p.turnBusy()` yielding (`internal/agent/memory/consolidation_phases_lifecycle.go`).
- **L2:** Replaced synchronous `markContacted` SQLite `UPDATE`s on the read path with an async coalescing drain queue (`internal/agent/memory/retrieval.go`); added turn-scoped `llm.WithEmbedCache(ctx)` (`internal/llm/embed_cache.go`, `internal/llm/embedding.go`, `internal/pipeline/pipeline_run.go`).
- **L3:** Batched DuckDB deletes (`IN (VALUES ...)`) in `internal/db/vecstore/vecstore.go`, skipped deletes on newly created `vec_%d` tables, added `Index.Sync(ctx)`, and wired proactive post-backfill sync via `ConsolidationOpts.SyncVectorIndex`.
- **Verification:** `go test ./internal/archfitness/... ./internal/llm/... ./internal/db/vecstore/... ./internal/agent/memory/... ./internal/pipeline/... ./internal/daemon/...` + `-race` + `CGO_ENABLED=0 go build ./...` + `architext validate` — **PASS**.

---

## 3. Branch 2: `feature/dashboard-memory-review-queue` (`03bb7023`)

Completes the **Phase 2 Gate before Phase 3 item 2**:
- Exposed `CreatedAt`/`DecidedAt` on `db.MemoryReviewRow` and `memory.ReviewCandidate`.
- Added canonical pipeline seam (`internal/pipeline/memory_review.go`).
- Added first-party Dashboard WS controls (`memory.review.list`, `memory.review.approve`, `memory.review.reject` in `internal/api/ws_control_memory_review.go`) honoring `api-is-external-only`, plus external REST routes (`GET /api/memory/review`, `POST /api/memory/review/{id}/approve`, `POST /api/memory/review/{id}/reject`).
- Added `Memory -> Review Queue` tab in `internal/api/dashboard/pages/memory.js` and `index.html`, and updated `ReviewNoticeText`.
- **Verification:** `go test ./internal/archfitness/... ./internal/api/... ./internal/agent/memory` + `go vet` + `architext validate` — **PASS**.

---

## 4. Branch 3: `feature/dreaming-s3-seed-packs` (`2c2c35d4`)

Completes **Phase 2.5 / Scenario S3 & Decision E**:
- Authored 5-candidate Decision E bake-off (`docs/decisions/2026-12-16-seed-pack-format.md`) choosing structured YAML (`.yaml`), registered in `docs/architext/data/decisions.json`.
- Added migration `213_seed_packs.sql` + `schema_ddl_seed_packs.go` (`seed_pack_loans`, `seed_pack_entries`), classified in `retention_registry.go`, and implemented `internal/db/seed_pack_repo.go`.
- Implemented `internal/agent/memory/seed_pack.go` (strict validation, preview-before-write, learned-wins precedence, trust framing, safe withdrawal) and `kopos seed check|lend|withdraw|list` CLI (`cmd/agent/seed.go`).
- **Verification:** `go test ./internal/archfitness/... ./internal/db/... ./internal/agent/memory/... ./cmd/agent/...` + `CGO_ENABLED=0 go build ./cmd/...` + `go vet` + `architext validate` — **PASS**.

---

## 5. Branch 4: `feature/dreaming-p3-inspiration` (this branch)

Completes **Phase 3 Slice 1 (Items 1–2: Idle Reflection Pass & `propose_only` Agency Candidate Provider)**:
- Added migration `214_inspiration_ideas.sql` + `schema_ddl_inspiration.go` (`inspiration_ideas`, `inspiration_log`), classified in `retention_registry.go`, `hygiene_retention_age_rules.go`, and `hygiene_curation_payloads.go`.
- Implemented `internal/db/inspiration_repo.go` (`LoadReflectionInputs`, `InsertIdea`, `RecordReflectionLog`, `PendingInspirationIdeas`, `MarkIdeaStatus`).
- Implemented `internal/agent/memory/consolidation_inspiration.go` (`phaseInspirationReflection`): reads recent episodes/facts/open loops, yields on `TurnBusy`, strips hallucinated evidence refs and drops ungrounded ideas, deduplicates by SHA-256, and records forensic logs.
- Implemented `internal/agency/inspiration_provider.go` (`InspirationProvider` with executor-less `ActionClassProposeIdea`, structurally degraded to `DispositionProposeOnly` by `Policy.Classify`), wired in `internal/daemon/daemon_tools.go`.
- **Verification:** `go test ./internal/archfitness/... ./internal/db/... ./internal/db/vecstore/... ./internal/agent/memory/... ./internal/agency/... ./internal/daemon/...` + `go vet` + `architext validate` — **PASS**.

---

## 6. Remaining Dreaming Plan Items

1. **Phase 2.4 (F8):** Benchmark `[compaction] use_digest` on a live store copy and measure prompt-cache impact.
2. **Phase 3 Items 3–7:** Proactive message delivery for `propose_only` proposals, Scenario Questionnaire initialization wizard (Decision C), Dashboard bounds/quiet-hours/pause switch, and `agency_decisions` feedback weighting.
