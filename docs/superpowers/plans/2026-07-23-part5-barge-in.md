# Part 5: Barge-In

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax.

**Goal:** While a turn is in flight, a new utterance cancels it, verifies the cancel actually quiesced, records the interruption in full, and only then dispatches the next utterance.

**Architecture:** Part 1 already made a turn end cleanly on cancellation: `finalizeTurn` reaps the process group, persists trace and diagnostics, and writes a `turn_interruptions` row on every exit. What is missing is the ability to CAUSE that cancellation from outside the turn, and to verify it completed. This part adds `pipeline.TurnCanceller` (turn id -> `context.CancelFunc`, registered at turn start, cleared at finalize) and wires the listen session to invoke it on a barge-in, in the strict order cancel -> reap -> verify quiesce -> record -> accept next. The interruption record's currently-defaulted columns (`tools_completed`, `tools_in_flight`, `side_effects_committed`, `quiesced`, `quiesce_ms`) are populated here, from the tool-work ledger and the quiesce check. Reuses Part 1's truncation-salvage shape: a cancelled turn's work is delivered marked truncated, not discarded.

**Tech Stack:** Go 1.26, `internal/pipeline` (Part 1's `finalizeTurn`, `TurnGroup`, `turn_interruptions`), `internal/listen` (Part 4), the tool-work ledger.

**Depends on:** Part 1 (finalizeTurn, turn_interruptions, process groups) and Part 4 (the listen session that detects the interrupting utterance).

## Global Constraints

- Gate: `just lint && go test -timeout 20m ./...`. Count issues with `--max-same-issues=0`.
- Architext-with-the-change hook. `architext validate .`; never `doctor --yes` alongside an edit.
- No `time.Sleep` in tests -- the quiesce test starts a turn that blocks, cancels it, and POLLS for the group's death and the goroutines' return within a deadline. No em-dashes. No unfinished markers. Non-test files under 500 lines. Every exported symbol referenced.
- **Cancellation is a state transition to recover from, not an abort.** The ordered sequence cancel -> reap -> verify quiesce -> record -> accept-next is the contract. A cancel that does not quiesce within its deadline is an INCIDENT: recorded as such, and the session refuses further barge-in rather than accumulating orphans behind a working-looking prompt.
- **What cancellation cannot do is stated, not hidden:** a tool that already sent mail or ran bash is not un-done. The `side_effects_committed` column, populated from the tool-work ledger, names the un-doable set. The truncated outcome must say so.

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/pipeline/turn_canceller.go` (create) | turn id -> CancelFunc registry |
| `internal/pipeline/turn_canceller_test.go` (create) | Register, cancel, clear, unknown-id |
| `internal/pipeline/pipeline_run.go` (modify) | Register at turn start, clear in finalize |
| `internal/pipeline/turn_finalize.go` (modify) | Populate the remaining interruption columns; verify quiesce |
| `internal/pipeline/turn_finalize_test.go` (modify) | Quiesce verified; incident on failure |
| `internal/listen/session.go` (modify) | Barge-in: cancel in the strict order, refuse on non-quiesce |
| `internal/listen/session_test.go` (modify) | A second utterance cancels the first, in order |

---

### Task 1: TurnCanceller

**Files:** Create `internal/pipeline/turn_canceller.go`, `internal/pipeline/turn_canceller_test.go`

**Interfaces:** Produces `type TurnCanceller`, `func (c *TurnCanceller) Register(turnID string, cancel context.CancelFunc)`, `func (c *TurnCanceller) Cancel(turnID string) bool`, `func (c *TurnCanceller) Clear(turnID string)`

- [ ] **Step 1: failing tests.** Register then Cancel invokes the func and returns true; Cancel on an unknown id returns false (not a panic); Clear removes the entry so a later Cancel is a no-op; concurrent Register/Cancel/Clear is race-free (mutex-guarded, run the test with -race). Model the locking on `TaskTracker` (`internal/pipeline/task_state.go`). Run RED.
- [ ] **Step 2: implement** the mutex-guarded map. `Cancel` reads under lock and invokes outside it (a CancelFunc must not run under the registry mutex).
- [ ] **Step 3: green, commit** `feat(pipeline): a turn can be cancelled by id from outside [no-arch]`.

---

### Task 2: register at start, clear at finalize

**Files:** Modify `internal/pipeline/pipeline_run.go`, `internal/pipeline/turn_finalize.go`
**Test:** `internal/pipeline/turn_finalize_test.go`

- [ ] **Step 1: failing test.** After a turn is created (stage 6), `Cancel(turnID)` cancels the run's context; after `finalizeTurn`, the entry is cleared so a late Cancel is a no-op. Wire the registry onto the `Pipeline` and register the run's `cancel` at turn creation, clear it in `finalizeTurn`. The registration must happen only once `turnID` is set (Part 1's empty-turn guard applies). Run RED.
- [ ] **Step 2: implement.** `Run` already derives a cancelable context; register its cancel keyed by `pc.turnID` right after `stageTurnCreation`, and add `p.turnCanceller.Clear(pc.turnID)` to `finalizeTurn` alongside the existing closure work.
- [ ] **Step 3: green, commit** `feat(pipeline): the run registers its cancel and clears it on finalize [no-arch]`.

---

### Task 3: populate the interruption record and verify quiesce

**Files:** Modify `internal/pipeline/turn_finalize.go`, `internal/pipeline/turn_finalize_test.go`

**Interfaces:** Consumes the tool-work ledger; extends `recordInterruption`

- [ ] **Step 1: failing tests.** On an interrupted turn: (a) `tools_completed`/`tools_in_flight` reflect the ledger's counts at cancel; (b) `side_effects_committed` names the committed, un-doable actions from the ledger; (c) `quiesced` is 1 with a `quiesce_ms` only after the process group is confirmed reaped AND the loop goroutines returned within the deadline; (d) if quiesce FAILS within the deadline, `quiesced` is 0 and the row records it as an incident. Run RED.
- [ ] **Step 2: implement.** `finalizeTurn` already reaps; add a bounded wait that confirms the group is gone and the turn's goroutines returned, measuring the duration. Read the tool-work ledger for the tool counts and the committed-side-effect set. Write all columns explicitly -- the `NOT NULL DEFAULT 1` columns (`reap_ok`, `quiesced`) must never be defaulted, per Part 1's review finding.
- [ ] **Step 3: green, commit** with Architext (the interruption record is now complete): `feat(pipeline): the interruption record is whole, and quiesce is verified not assumed`.

---

### Task 4: barge-in in the listen session

**Files:** Modify `internal/listen/session.go`, `internal/listen/session_test.go`

**Interfaces:** Consumes `TurnCanceller` (Task 1)

- [ ] **Step 1: failing test** against scripted capture: a first utterance dispatches a turn that BLOCKS (a fake runner that waits on a signal); a second speech segment arriving while it is in flight triggers barge-in -- the session Cancels the first turn, waits for quiesce, and only THEN dispatches the second. Assert the strict order and assert that if quiesce does not complete within the deadline the session refuses the second barge-in and surfaces it. No sleep: drive the fakes and poll. Run RED.
- [ ] **Step 2: implement** the barge-in path: on a new segment while a turn is in flight, call `TurnCanceller.Cancel(inFlightTurnID)`, wait for the finalize to report quiesce (a done signal from the run, or a bounded poll of the interruption record), then proceed. On non-quiesce, refuse and log -- do not stack a second turn behind an unreaped first.
- [ ] **Step 3: green, commit** with Architext (barge-in is a new control flow): `feat(listen): a new utterance interrupts the turn in flight, in the recovered order`.

---

### Task 5: full gate

- [ ] `just lint && go test -timeout 20m ./...` exit 0.
- [ ] The barge-in and quiesce tests 5x each -- cancellation timing is the flakiest surface here; one pass proves nothing.
- [ ] Run the barge-in test under `-race`.
- [ ] Slop gates green.
- [ ] Commit fixes.

---

## Self-Review

Covers spec Part 5 (barge-in) and completes the interruption record Part 1 deliberately left partial. The recover-not-abort framing is enforced by the ordered sequence in Task 4 and the incident-on-non-quiesce refusal. The un-doable-side-effect limit is stated and recorded (Task 3, `side_effects_committed`). Every interruption column that Part 1 left defaulted is populated here, honouring Part 1's own review finding that `reap_ok`/`quiesced` must be set explicitly. Dependencies on Parts 1 and 4 are stated. Type consistency: `TurnCanceller` (Task 1) is registered in Task 2 and consumed in Task 4; the `turn_interruptions` columns are those created in Part 1's migration 097.
