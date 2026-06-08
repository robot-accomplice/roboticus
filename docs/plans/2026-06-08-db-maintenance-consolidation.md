# DB Maintenance Consolidation + FTS Corruption Resilience — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make `mechanic --repair` the single, daemon-aware DB-maintenance command (folding in and retiring `defrag`), and harden the runtime so the recurring *transient* fts5 "corruption" false-positives stop surfacing as `needs_manual_action`/blocked-backups, while genuinely-damaged `memory_fts` auto-heals from source.

**Architecture:** The recurring "corruption" is a false positive from running fts5 `quick_check` against the **live** DB while triggers write `memory_fts` and WAL checkpoints run (confirmed by the existing `"treating as transient live FTS/WAL check"` remediation in `internal/db/maintenance.go`, which is absent from v1.0.12). We (1) centralize maintenance in `internal/db` and expose it through one CLI command, (2) route destructive maintenance through the running daemon's own store connection (no second-process corruption vector), (3) make the heartbeat health gate trust only the consistent-snapshot result, and (4) make real `memory_fts` corruption auto-rebuild from the authoritative tables instead of demanding a human.

**Tech Stack:** Go, `modernc.org/sqlite` v1.47.0 (WAL, `synchronous=NORMAL`, `mmap_size=0`), cobra CLI, `internal/daemoncontrol` HTTP control client, fts5.

> **STATUS (2026-06-08): Tasks 1, 4, 5, 6 COMPLETE** (commits on `c/v1.1.0-program`); Tasks 2, 3 and the single-writer split remain deferred as below.
>
> **EXECUTION SCOPE (2026-06-08):** This pass implements **Tasks 1, 4, 5, 6 only** — the consolidation, daemon-routing, and defrag retirement. **Tasks 2 (auto-rebuild from source) and 3 (snapshot-only heartbeat) are DEFERRED**, and the **single-writer read/write split is DEFERRED**, all by operator decision. Justification (Rule 16): the recurring corruption is a *benign transient* already neutralized in HEAD by snapshot-disambiguation, so the runtime-prevention tasks are defense-in-depth, not a fix — they carry hot-path risk and warrant their own soak, while this pass is a safe, self-contained CLI/daemon consolidation. `RunMaintenance` (Task 1) therefore uses the **existing** `CheckHealth` + `RepairDerivedStructures(ctx,true)` as-is (a genuinely-unparseable fts5 error still reports `needs_manual_action` here — that is the deferred Task 2's job).

**Root-cause evidence (for the executor):**
- `internal/db/maintenance.go` already does live-check → `quickCheckConsistentSnapshot` (VACUUM INTO) → re-check, logging `"treating as transient live FTS/WAL check"`. This disambiguation is **post-v1.0.12** (`git show v1.0.12:internal/db/maintenance.go` has 0 occurrences).
- `internal/db/derived_repair.go:120-127` bails to `needs_manual_action` when the quick_check failure can't be mapped to a rootpage — which is exactly the fts5 case (`assessQuickCheckReport` can't parse `fts5: corruption found reading blob …`).
- Durability PRAGMAs are sound (WAL + NORMAL + no mmap), so this is **not** physical write-tearing; it is a read-time race in the *checker*.

---

## File Structure

- `internal/db/maintenance.go` — **owns** the maintenance pipeline. Add `RunMaintenance(ctx, MaintenanceOptions) (MaintenanceReport, error)`: snapshot-safe integrity check → fts rebuild (only if real corruption) → stale prune → `PRAGMA incremental_vacuum`. (Today the maintenance steps are inlined in `cmd/admin/defrag.go:runDefragDB`; move them here so the CLI stays thin and under the 500-line cap.)
- `internal/db/derived_repair.go` — make `assessQuickCheckReport`/`maybeRepairDerivedCorruption` treat an **fts5-class** error on `memory_fts*` as repairable → unconditional `rebuildDerivedStructures` fallback.
- `internal/schedule/tasks.go` — `MaintenanceLoopTask` (TaskCacheEvict) health gate trusts the snapshot-confirmed result only.
- `internal/api/routes/maintenance.go` (new) — `POST /api/admin/maintenance` runs `Store.RunMaintenance` on the daemon's store.
- `internal/daemoncontrol/maintenance.go` (new) — `Client.RunMaintenance(ctx, opts)` (mirror `breakers.go`).
- `cmd/admin/mechanic.go` — `--repair` calls `RunMaintenance`; if a daemon is live, route through `daemoncontrol.Client`, else open the store directly.
- `cmd/admin/defrag.go` — **deleted**. `runDefragCode` (code-quality scanner) moves to `scripts/codescan/main.go` (run via `go run ./scripts/codescan`), out of the shipped CLI.
- `cmd/admin/commands.go` — drop `defrag` registration.

---

## Task 1: Centralize the maintenance pipeline in `internal/db`

**Files:**
- Modify: `internal/db/maintenance.go`
- Test: `internal/db/maintenance_test.go`

- [ ] **Step 1: Failing test** — `TestRunMaintenance_HealthyDB_RebuildsNothingAndReports`

```go
func TestRunMaintenance_HealthyDB(t *testing.T) {
    s := openTestStore(t)            // existing helper pattern in db tests
    seedMemories(t, s, 5)            // insert into episodic_memory etc.
    rep, err := s.RunMaintenance(context.Background(), MaintenanceOptions{Vacuum: true})
    if err != nil { t.Fatalf("RunMaintenance: %v", err) }
    if !rep.Healthy { t.Fatalf("want healthy, got %+v", rep) }
    if rep.FTSRebuilt { t.Fatalf("healthy DB must not rebuild fts") }
    if rep.IntegritySource != "snapshot" && rep.IntegritySource != "live" {
        t.Fatalf("unexpected integrity source %q", rep.IntegritySource)
    }
}
```

- [ ] **Step 2: Run → FAIL** (`RunMaintenance` undefined): `go test ./internal/db -run TestRunMaintenance_HealthyDB -v`
- [ ] **Step 3: Implement** `MaintenanceOptions{Vacuum bool; Prune bool}`, `MaintenanceReport{Healthy bool; IntegritySource string; FTSRebuilt bool; PrunedRows int64; QuickCheck []string; Detail string}`, and `RunMaintenance`:
  1. `report := s.CheckHealth(ctx)` (existing snapshot-confirming path) → set `Healthy`, `IntegritySource` (`"snapshot"` if the live check failed but snapshot passed, else `"live"`).
  2. If **not** healthy: call `RepairDerivedStructures(ctx, true)`; set `FTSRebuilt = (status=="repaired")`. Surface `needs_manual_action` in `Detail` (do not silently pass).
  3. If `opts.Prune`: prune stale derived rows (reuse existing prune helpers used by `runDefragDB`).
  4. If `opts.Vacuum`: `PRAGMA incremental_vacuum` (NOT full `VACUUM` while routed through the daemon — incremental is online-safe; full VACUUM only on the offline/no-daemon path, gated by an `opts.FullVacuum` set only by the local path).
- [ ] **Step 4: Run → PASS**
- [ ] **Step 5: Commit** `feat(db): centralize maintenance pipeline in Store.RunMaintenance`

## Task 2: Auto-rebuild real fts5 corruption from source (kill `needs_manual_action` for memory_fts)

**Files:**
- Modify: `internal/db/derived_repair.go` (`assessQuickCheckReport` + a new fts5-error path in `maybeRepairDerivedCorruption`)
- Test: `internal/db/derived_repair_test.go`

- [ ] **Step 1: Failing test** — corrupt only the fts shadow content, assert auto-rebuild repairs it.

```go
func TestRepairDerived_FTS5ErrorRebuildsFromSource(t *testing.T) {
    s := openTestStore(t); seedMemories(t, s, 8)
    corruptMemoryFTSSegment(t, s)     // helper: scribble a memory_fts_data blob
    rep, err := s.RepairDerivedStructures(context.Background(), true)
    if err != nil { t.Fatalf("repair: %v", err) }
    if rep.Status != "repaired" { t.Fatalf("want repaired, got %q (%s)", rep.Status, rep.Detail) }
    // fts now answers queries again
    var n int
    if err := s.QueryRowContext(context.Background(),
        "SELECT count(*) FROM memory_fts WHERE memory_fts MATCH 'mem'").Scan(&n); err != nil {
        t.Fatalf("post-repair fts query: %v", err)
    }
}
```

- [ ] **Step 2: Run → FAIL** (current code returns `needs_manual_action`).
- [ ] **Step 3: Implement** — in `assessQuickCheckReport`, if any report line matches an fts5 corruption signature (`fts5:` AND names a `memory_fts` object, via a new `fts5CorruptionPattern`), set `Repairable = true` and `Objects = ["memory_fts"]` even when rootpage→name mapping yields nothing. Keep the existing conservative behavior for non-fts/authoritative objects (still `needs_manual_action`).
- [ ] **Step 4: Run → PASS**; also run `go test ./internal/db -run TestRepairDerived -v`
- [ ] **Step 5: Commit** `fix(db): auto-rebuild fts5 corruption from source instead of needs_manual_action`

## Task 3: Heartbeat health gate trusts the consistent snapshot only

**Files:**
- Modify: `internal/schedule/tasks.go` (`MaintenanceLoopTask.Run`, ~L210-225)
- Test: `internal/schedule/tasks_test.go`

- [ ] **Step 1: Failing test** — a live-check failure that the snapshot disproves must yield `TaskResult{Success:true}` with a transient note, not a failure.

```go
func TestMaintenanceLoop_TransientLiveFTSIsNotAFailure(t *testing.T) {
    // fake Store whose live quick_check returns an fts5 error but whose
    // consistent snapshot returns "ok" -> task must succeed (transient).
    res := runMaintenanceLoopWith(t, fakeHealth{live: ftsErrLines, snapshot: okLines})
    if !res.Success { t.Fatalf("transient live fts must not fail the task: %s", res.Message) }
}
```

- [ ] **Step 2: Run → FAIL**
- [ ] **Step 3: Implement** — replace the raw `quickCheckLines`+repair branch with a call to the snapshot-confirming `CheckHealth`; only `Success:false` when `report.Healthy == false` (snapshot also failed). On snapshot-confirmed failure, invoke `RepairDerivedStructures(ctx,true)` (now auto-rebuilds, Task 2) and report the outcome.
- [ ] **Step 4: Run → PASS**
- [ ] **Step 5: Commit** `fix(schedule): heartbeat health trusts consistent snapshot, not live fts race`

## Task 4: Daemon maintenance endpoint + control-client method

**Files:**
- Create: `internal/api/routes/maintenance.go` + `_test.go`
- Create: `internal/daemoncontrol/maintenance.go` + `_test.go`
- Modify: route registration (mirror how `breakers`/`admin` routes are registered)

- [ ] **Step 1: Failing test (route)** — `POST /api/admin/maintenance` returns the report JSON; calls `Store.RunMaintenance`.
- [ ] **Step 2: FAIL** → **Step 3: Implement** handler (decode `{vacuum,prune}`, call store, encode `MaintenanceReport`). Mirror `internal/api/routes/admin.go` handler style + `writeError`.
- [ ] **Step 4: PASS**
- [ ] **Step 5: Failing test (client)** — `daemoncontrol.Client.RunMaintenance` posts and decodes the report (mirror `breakers.go` + its test).
- [ ] **Step 6: FAIL → Implement → PASS**
- [ ] **Step 7: Commit** `feat(daemon): expose maintenance over the control channel`

## Task 5: `mechanic --repair` routes through the daemon when live; folds in DB maintenance

**Files:**
- Modify: `cmd/admin/mechanic.go`
- Test: `cmd/admin/mechanic_test.go`

- [ ] **Step 1: Failing test** — when a control client is reachable, `--repair` calls `client.RunMaintenance` (not a direct store open); when not, it opens the store and calls `RunMaintenance`. Use an injected client/dialer seam.
- [ ] **Step 2: FAIL**
- [ ] **Step 3: Implement** — build a `daemoncontrol.Client` exactly like `cmd/models/circuit.go:circuitControlClient()`; probe reachability (existing health ping). If up → route; else → `db.Open` + `RunMaintenance(FullVacuum:true)`. Print the report through the existing `printMechanicAction` surface. Keep `mechanic.go` under the file-size cap by moving any new helpers into `internal/db`.
- [ ] **Step 4: PASS**
- [ ] **Step 5: Commit** `feat(mechanic): repair routes through the daemon; folds in DB maintenance`

## Task 6: Retire `defrag`; rehome the code-quality scanner

**Files:**
- Delete: `cmd/admin/defrag.go`
- Create: `scripts/codescan/main.go` (the `runDefragCode` body, as a `go run ./scripts/codescan` dev tool)
- Modify: `cmd/admin/commands.go` (drop defrag registration); grep-fix any help/docs/CI references

- [ ] **Step 1:** Move `runDefragCode` + its patterns verbatim into `scripts/codescan/main.go` (`package main`, `func main()`). Run: `go run ./scripts/codescan` → expected: same legacy/TODO report as before.
- [ ] **Step 2:** Delete `cmd/admin/defrag.go`; remove its registration in `commands.go`.
- [ ] **Step 3:** `grep -rn "defrag" --include='*.go' . docs .github` → update/remove references (help text, docs, CI recipes). Expected: no dangling `defrag` command references.
- [ ] **Step 4:** `go build ./...` → PASS.
- [ ] **Step 5: Commit** `refactor: retire defrag; DB maintenance lives in mechanic, code-scan in scripts/codescan`

## Task 7: Verify, soak, document

- [ ] `gofmt -l`, `go vet ./...`, `golangci-lint run ./...`, `go test ./...`, `go test -race ./internal/db ./internal/schedule` → all green.
- [ ] Focused soak: a managed-server soak that drives memory writes while `mechanic --repair` runs through the daemon, asserting no `needs_manual_action`, no backup-block, and a clean post-run integrity-check. (Reuse the behavior-soak managed-server harness on `~/.roboticus-dev` :18790; never production.)
- [ ] `architext validate`; add a `decisions.json` entry (`fts-transient-corruption-resilience`), update `rules.json` if a maintenance invariant is added, add a roadmap entry for the **soak-gated read/write pool split** (single-writer) with justification (defense-in-depth; low marginal value now that snapshot-disambiguation lands; needs its own soak).
- [ ] Update `docs/regression-test-matrix.md` (R-DBM rows), `CHANGELOG.md`, and Release Truth (`v1-1-0.json`) — this is the productionized fix for the recurring fts5 false-positive corruption + the v1.0.12 catch-up gap context.
- [ ] Commit `docs: record fts corruption-resilience + maintenance consolidation`.

---

## Self-Review

- **Spec coverage:** defrag retirement (T6) ✓; route-through-daemon (T4+T5) ✓; runtime prevention — snapshot-only health (T3) + auto-rebuild (T2) ✓; single-writer — **scoped as a soak-gated roadmap item in T7, not built naively** (honest deviation: naive `SetMaxOpenConns(1)` serializes reads = regression; marginal value low post-snapshot-disambiguation). Surface this to the user at handoff.
- **Type consistency:** `MaintenanceOptions{Vacuum,Prune,FullVacuum}`, `MaintenanceReport{Healthy,IntegritySource,FTSRebuilt,PrunedRows,QuickCheck,Detail}`, `RunMaintenance`, `RepairDerivedStructures(ctx,bool)`, `Client.RunMaintenance` — used consistently T1→T5.
- **Placeholders:** none — each task has concrete files, test, and commit.
