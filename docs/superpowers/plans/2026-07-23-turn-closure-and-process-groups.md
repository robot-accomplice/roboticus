# Turn Closure and Process Groups Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every pipeline turn reaches a terminal state and releases its resources on every exit path, including cancellation, and records what it was doing when it stopped.

**Architecture:** `Run` already end-brackets dedup, the session lock and the stage watchdog with `defer`. The turn's own closing calls do not: `storeTrace`, `storeTurnDiagnostics` and `tasks.Complete` sit on the success path, so a cancelled turn loses its forensic record and leaves an open task. Tool subprocesses use raw `exec.CommandContext`, which kills the direct child only, orphaning grandchildren. This plan moves closure into one deferred `finalizeTurn`, gives each turn a killable process group, and writes a durable interruption record.

**Tech Stack:** Go 1.26, SQLite (migrations under `internal/db/migrations/`), `internal/proc` for process groups, zerolog.

## Global Constraints

- Gate for every commit: `just lint && go test -timeout 20m ./...` — `just lint` is `go vet` + `scripts/check-test-sleeps.sh` + `golangci-lint run`.
- Run `golangci-lint run --max-same-issues=0` when counting issues; the default caps at 3 per rule and hides the tail.
- A file added or deleted under `internal/` or `cmd/` requires a `docs/architext/data/` change staged in the SAME commit, or the literal string `[no-arch]` in the commit message. A pre-commit hook enforces this.
- After editing Architext data run `architext validate .`. Do NOT run `architext doctor --yes` in the same command as an edit; it reverts unstaged data changes.
- No `time.Sleep` in tests. `scripts/check-test-sleeps.sh` fails the build. Poll a condition instead.
- No em-dashes in new Go comments. `TestSlopRatchet_EmDashCountDoesNotGrow` is at a fixed budget.
- No `TODO`/`FIXME`/`HACK`/`XXX`/`STUB` comments. `TestSlopAudit_NoUnfinishedWorkMarkers` allows zero.
- Non-test Go files stay under 500 lines. `TestSlopRatchet_OversizedFileCountDoesNotGrow` is at 13.
- Every exported symbol must be referenced. `TestSlopAudit_NoDeadExportedSymbols` has an empty ratchet.
- Truncate strings with `textutil.TruncateBytes`, never `s[:n]`.
- Migrations are numbered sequentially. The highest existing is `096_delivery_queue_idempotency_unique.sql`, so the next is `097`.

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/pipeline/task_state.go` (modify) | Add `TaskInterrupted` state and `TaskTracker.Interrupt` |
| `internal/pipeline/turn_finalize.go` (create) | `finalizeTurn`: the one deferred closure |
| `internal/pipeline/turn_finalize_test.go` (create) | Closure behaviour on success, error and cancellation |
| `internal/db/migrations/097_turn_interruptions.sql` (create) | `turn_interruptions` table |
| `internal/db/schema_ddl.go` (modify) | Same table in the canonical schema |
| `internal/proc/group.go` (create) | `InGroup` / `KillGroup`: exported group control |
| `internal/proc/group_test.go` (create) | Grandchild reaping |
| `internal/pipeline/pipeline_context.go` (modify) | `procGroup` field on `pipelineContext` |
| `internal/pipeline/pipeline_run.go` (modify) | Install the `finalizeTurn` defer |
| `internal/agent/tools/scoped_cli.go` (modify) | Spawn into the turn's group |
| `internal/agent/tools/ghola.go` (modify) | Spawn into the turn's group |
| `internal/core/script_exec.go` (modify) | Spawn into the turn's group |

---

### Task 1: Add the interrupted task state

A task that was cancelled is neither completed nor failed. Without a third state, `finalizeTurn` has to lie in one direction.

**Files:**
- Modify: `internal/pipeline/task_state.go:12-16` (state constants), `:20-30` (String)
- Test: `internal/pipeline/task_state_test.go`

**Interfaces:**
- Consumes: nothing
- Produces: `TaskInterrupted TaskState`, `func (tt *TaskTracker) Interrupt(id, reason string)`

- [ ] **Step 1: Write the failing test**

Append to `internal/pipeline/task_state_test.go`:

```go
// A cancelled turn's task is neither completed nor failed. Recording it as either loses the
// distinction that matters in forensics: whether the work stopped because it finished, because it
// broke, or because something took the turn away from it.
func TestTaskTracker_InterruptIsItsOwnTerminalState(t *testing.T) {
	tt := NewTaskTracker()
	tt.Create("task-1", "sess-1", "do the thing")
	tt.Start("task-1", "turn-1")

	tt.Interrupt("task-1", "barge-in")

	got, ok := tt.Get("task-1")
	if !ok {
		t.Fatal("task must still be tracked after interruption")
	}
	if got.State != TaskInterrupted {
		t.Errorf("State = %v, want TaskInterrupted", got.State)
	}
	if got.State == TaskCompleted || got.State == TaskFailed {
		t.Error("an interrupted task must not be recorded as completed or failed")
	}
	if got.Error != "barge-in" {
		t.Errorf("Error = %q, want the interruption reason recorded", got.Error)
	}
	if got.CompletedAt == nil {
		t.Error("an interrupted task is terminal and must carry a completion timestamp")
	}
}

func TestTaskState_InterruptedHasAString(t *testing.T) {
	if got := TaskInterrupted.String(); got != "interrupted" {
		t.Errorf("TaskInterrupted.String() = %q, want %q", got, "interrupted")
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/pipeline/ -run 'TaskTracker_Interrupt|TaskState_Interrupted' -count=1`
Expected: FAIL, `undefined: TaskInterrupted`

- [ ] **Step 3: Write minimal implementation**

In `internal/pipeline/task_state.go`, add to the state block:

```go
	TaskInterrupted                // stopped before finishing, by cancellation rather than failure
```

Add to `String()`:

```go
	case TaskInterrupted:
		return "interrupted"
```

Add the method next to `Fail`:

```go
// Interrupt transitions a task to interrupted, recording why.
//
// Interrupted is deliberately NOT Failed. A failure is the task's own; an interruption is something
// that happened TO it, and a forensic reader distinguishing "this broke" from "we took the turn
// away" needs the states to differ.
func (tt *TaskTracker) Interrupt(id, reason string) {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	if t, ok := tt.tasks[id]; ok {
		t.State = TaskInterrupted
		t.Error = reason
		now := time.Now()
		t.CompletedAt = &now
	}
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/pipeline/ -run 'TaskTracker_Interrupt|TaskState_Interrupted' -count=1`
Expected: PASS

If `tt.Get` does not exist, read `internal/pipeline/task_state.go` for the accessor the existing tests use and match it.

- [ ] **Step 5: Commit**

```bash
git add internal/pipeline/task_state.go internal/pipeline/task_state_test.go
git commit -m "feat(pipeline): a task can be interrupted, which is not the same as failed [no-arch]"
```

---

### Task 2: Exported process-group control

`internal/proc` has `configureProcessGroup` and `killProcessGroup`, both unexported and reachable only through `proc.Start`. The tool paths use `exec.CommandContext` directly and cannot get at them.

**Files:**
- Create: `internal/proc/group.go`
- Test: `internal/proc/group_test.go`

**Interfaces:**
- Consumes: `configureProcessGroup(*exec.Cmd)`, `killProcessGroup(*os.Process)` (existing, unexported, same package)
- Produces: `func InGroup(cmd *exec.Cmd)`, `func KillGroup(p *os.Process) error`

- [ ] **Step 1: Write the failing test**

Create `internal/proc/group_test.go`:

```go
package proc_test

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"roboticus/internal/proc"
)

const grandchildHelperEnv = "GO_PROC_GRANDCHILD_HELPER"

// TestGrandchildHelper is not a real test: it is re-exec'd as a child that spawns its OWN child and
// prints that grandchild's pid. This is the repo's established helper-process idiom (see
// internal/proc/process_test.go), used here instead of `sh -c` so no shell is involved: a shell
// invocation in a test is a pattern that gets copied to places where the argument is not a literal.
func TestGrandchildHelper(t *testing.T) {
	if os.Getenv(grandchildHelperEnv) == "" {
		return
	}
	grandchild := exec.Command(os.Args[0], "-test.run=^TestGrandchildSleeper$")
	grandchild.Env = append(os.Environ(), "GO_PROC_GRANDCHILD_SLEEPER=1")
	if err := grandchild.Start(); err != nil {
		os.Exit(2)
	}
	_, _ = os.Stdout.WriteString(strconv.Itoa(grandchild.Process.Pid) + "\n")
	_ = grandchild.Wait()
}

// TestGrandchildSleeper is the grandchild: it blocks until killed.
func TestGrandchildSleeper(t *testing.T) {
	if os.Getenv("GO_PROC_GRANDCHILD_SLEEPER") == "" {
		return
	}
	select {}
}

// THE LEAK THIS CLOSES. exec.CommandContext kills the direct child only. A child that spawned its
// own child leaves that grandchild running, reparented to init, invisible to the caller that thought
// it had cancelled the work.
func TestKillGroup_ReapsGrandchildren(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestGrandchildHelper$")
	cmd.Env = append(os.Environ(), grandchildHelperEnv+"=1")
	proc.InGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	t.Cleanup(func() { _ = proc.KillGroup(cmd.Process); _, _ = cmd.Process.Wait() })

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("could not read the grandchild pid: %v", err)
	}
	grandchild, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("parse grandchild pid %q: %v", line, err)
	}
	if !proc.IsAlive(grandchild) {
		t.Fatalf("setup: grandchild %d should be running", grandchild)
	}

	if err := proc.KillGroup(cmd.Process); err != nil {
		t.Fatalf("KillGroup: %v", err)
	}
	_, _ = cmd.Process.Wait()

	// Poll rather than sleep: the guard forbids fixed waits, and a poll answers as soon as the
	// kernel has reaped rather than after a guessed interval.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !proc.IsAlive(grandchild) {
			return
		}
	}
	t.Errorf("grandchild %d survived KillGroup; killing the direct child alone orphans it, which is "+
		"the defect this exists to prevent", grandchild)
}

// A nil command must be tolerated: callers reach InGroup on paths where the command may not have
// been built. The assertion is that the process survives the call, which is what a panic here would
// take away.
func TestInGroup_IsSafeOnANilCommand(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("InGroup(nil) panicked: %v", r)
		}
	}()
	proc.InGroup(nil)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	proc.InGroup(cmd)
	if cmd.SysProcAttr == nil {
		t.Error("InGroup must set SysProcAttr on a real command, or KillGroup has no group to signal")
	}
}

func TestKillGroup_IsSafeOnANilProcess(t *testing.T) {
	if err := proc.KillGroup(nil); err != nil {
		t.Errorf("KillGroup(nil) = %v, want nil: a turn with no subprocess must not error on reap", err)
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/proc/ -run 'KillGroup|InGroup' -count=1`
Expected: FAIL, `undefined: proc.InGroup`

- [ ] **Step 3: Write minimal implementation**

Create `internal/proc/group.go`:

```go
// group.go exposes process-group control to callers that build their own exec.Cmd.
//
// proc.Start already puts its children in a group, but the tool paths (scoped_cli, ghola,
// script_exec) construct exec.Cmd directly and cannot reach it. exec.CommandContext kills only the
// direct child on cancellation, so a shell's children, a browser's renderers, and anything else a
// tool spawned survive as orphans. Exporting the two operations lets those paths opt in without
// restructuring onto proc.Start.
package proc

import (
	"os"
	"os/exec"
)

// InGroup puts cmd in its own process group so KillGroup can reap it and everything it spawns.
// It must be called before Start. A nil cmd is ignored: callers reach this on paths where the
// command may not have been built.
func InGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	configureProcessGroup(cmd)
}

// KillGroup sends SIGKILL to the process's entire group, falling back to the process alone if the
// group signal fails. A nil process is not an error: a turn that spawned nothing still gets reaped.
func KillGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	return killProcessGroup(p)
}
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/proc/ -run 'KillGroup|InGroup' -count=1 -v`
Expected: PASS on all three

- [ ] **Step 5: Commit**

```bash
git add internal/proc/group.go internal/proc/group_test.go
git commit -m "feat(proc): expose process-group control to callers building their own exec.Cmd [no-arch]"
```

---

### Task 3: The turn_interruptions table

**Files:**
- Create: `internal/db/migrations/097_turn_interruptions.sql`
- Modify: `internal/db/schema_ddl.go` (add the same table beside `delivery_queue`)
- Test: `internal/db/schema_test.go` (or the file the package uses for schema assertions)

**Interfaces:**
- Consumes: nothing
- Produces: table `turn_interruptions`, columns as below

- [ ] **Step 1: Write the failing test**

Append to `internal/db/schema_test.go` (create it if the package has no schema test file, `package db`):

```go
// The interruption record is the forensic output of a cancelled turn. Its columns are asserted
// because a missing one is only discovered when someone needs the record and it is not there.
func TestSchema_TurnInterruptionsCarriesTheForensicColumns(t *testing.T) {
	store := testutil.TempStore(t)
	rows, err := store.QueryContext(context.Background(), `PRAGMA table_info(turn_interruptions)`)
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	defer func() { _ = rows.Close() }()

	got := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt any
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got[name] = true
	}
	for _, col := range []string{
		"id", "turn_id", "session_id", "reason", "stage",
		"elapsed_ms", "tools_completed", "tools_in_flight",
		"side_effects_committed", "processes_reaped", "reap_ok",
		"quiesced", "quiesce_ms", "created_at",
	} {
		if !got[col] {
			t.Errorf("turn_interruptions is missing column %q", col)
		}
	}
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/db/ -run 'TurnInterruptionsCarries' -count=1`
Expected: FAIL, every column reported missing (the table does not exist, so `table_info` returns no rows)

- [ ] **Step 3: Write minimal implementation**

Create `internal/db/migrations/097_turn_interruptions.sql`:

```sql
-- One row per interrupted turn: what it was doing when something took the turn away from it.
--
-- A cancelled turn previously left no record at all. storeTrace and storeTurnDiagnostics sit on the
-- pipeline's success path, so cancellation skipped both -- losing the forensic record at exactly the
-- moment it is most wanted, and leaving the task open behind it.
--
-- stage is the load-bearing column. It answers "which stage was running when cancellation arrived"
-- from data, which is how the audit of which stages honour ctx gets done without reading every
-- stage and hoping.
--
-- side_effects_committed names what cannot be undone. Cancelling a turn does not un-send an email or
-- un-run a shell command, and a record that omits them describes a turn that did less than it did.
CREATE TABLE IF NOT EXISTS turn_interruptions (
    id TEXT PRIMARY KEY,
    turn_id TEXT NOT NULL,
    session_id TEXT NOT NULL,
    reason TEXT NOT NULL,
    stage TEXT NOT NULL DEFAULT '',
    elapsed_ms INTEGER NOT NULL DEFAULT 0,
    tools_completed INTEGER NOT NULL DEFAULT 0,
    tools_in_flight INTEGER NOT NULL DEFAULT 0,
    side_effects_committed TEXT NOT NULL DEFAULT '',
    processes_reaped INTEGER NOT NULL DEFAULT 0,
    reap_ok INTEGER NOT NULL DEFAULT 1,
    quiesced INTEGER NOT NULL DEFAULT 1,
    quiesce_ms INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_turn_interruptions_turn ON turn_interruptions(turn_id);
```

In `internal/db/schema_ddl.go`, add the identical `CREATE TABLE` and `CREATE INDEX` immediately after the `delivery_queue` block.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/db/ -run 'TurnInterruptionsCarries' -count=1`
Expected: PASS

- [ ] **Step 5: Commit**

Architext: this adds a persistence fact, so Release Truth must move in the same commit.

```bash
# Add a bugFixes entry to docs/architext/data/releases/v1-7-0.json with id
# "turn-interruption-record", then:
architext validate .
git add internal/db/migrations/097_turn_interruptions.sql internal/db/schema_ddl.go \
        internal/db/schema_test.go docs/architext/data/releases/v1-7-0.json
git commit -m "feat(db): turn_interruptions records what a cancelled turn was doing"
```

---

### Task 4: finalizeTurn

**Files:**
- Create: `internal/pipeline/turn_finalize.go`
- Test: `internal/pipeline/turn_finalize_test.go`
- Modify: `internal/pipeline/pipeline_context.go` (add `procGroup` and `stage` fields)
- Modify: `internal/pipeline/pipeline_run.go:66-70` (install the defer next to the existing `annotateTurnError` defer)

**Interfaces:**
- Consumes: `TaskInterrupted`, `TaskTracker.Interrupt` (Task 1); `proc.KillGroup` (Task 2); `turn_interruptions` (Task 3); existing `p.storeTrace`, `p.storeTurnDiagnostics`
- Produces: `func (p *Pipeline) finalizeTurn(ctx context.Context, pc *pipelineContext, err error)`

- [ ] **Step 1: Write the failing test**

Create `internal/pipeline/turn_finalize_test.go`:

```go
package pipeline

import (
	"context"
	"testing"
)

// THE DEFECT. Run end-brackets dedup, the session lock and the watchdog with defers, but the turn's
// own closing calls -- storeTrace, storeTurnDiagnostics, tasks.Complete -- sit on the SUCCESS path.
// A cancelled turn therefore loses its trace and diagnostics precisely when the forensic record
// matters most, and leaves its task open forever.
//
// finalizeTurn runs on every exit. These tests pin all three exits.
func TestFinalizeTurn_CancelledTurnStillPersistsItsRecord(t *testing.T) {
	p, pc := newFinalizeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p.finalizeTurn(ctx, pc, ctx.Err())

	task, ok := p.tasks.Get(pc.taskID)
	if !ok {
		t.Fatal("the task must still be tracked")
	}
	if task.State != TaskInterrupted {
		t.Errorf("task state = %v, want TaskInterrupted", task.State)
	}
	if !tracePersisted(t, p, pc.turnID) {
		t.Error("a cancelled turn's trace must be persisted; it is the record most worth having")
	}
	if !interruptionRecorded(t, p, pc.turnID) {
		t.Error("a cancelled turn must leave an interruption record")
	}
}

func TestFinalizeTurn_SuccessfulTurnCompletesItsTask(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	p.finalizeTurn(context.Background(), pc, nil)

	task, _ := p.tasks.Get(pc.taskID)
	if task.State != TaskCompleted {
		t.Errorf("task state = %v, want TaskCompleted", task.State)
	}
	if interruptionRecorded(t, p, pc.turnID) {
		t.Error("a successful turn must not leave an interruption record")
	}
}

func TestFinalizeTurn_FailedTurnFailsItsTask(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	p.finalizeTurn(context.Background(), pc, errFinalizeFixture)

	task, _ := p.tasks.Get(pc.taskID)
	if task.State != TaskFailed {
		t.Errorf("task state = %v, want TaskFailed: a failure is the task's own, not an interruption",
			task.State)
	}
}

// Calling twice must not double-write. Run defers it, and a stage that already finalized on an early
// return would otherwise produce two records for one turn.
func TestFinalizeTurn_IsIdempotent(t *testing.T) {
	p, pc := newFinalizeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p.finalizeTurn(ctx, pc, ctx.Err())
	p.finalizeTurn(ctx, pc, ctx.Err())

	if n := interruptionCount(t, p, pc.turnID); n != 1 {
		t.Errorf("interruption records = %d, want 1", n)
	}
}
```

Write the four helpers (`newFinalizeFixture`, `tracePersisted`, `interruptionRecorded`, `interruptionCount`) in the same file, following the fixture style already used in `internal/pipeline/post_turn_test.go`. `newFinalizeFixture` returns a `*Pipeline` over `testutil.TempStore(t)` with `tasks: NewTaskTracker()`, and a `*pipelineContext` whose `session`, `turnID`, `taskID`, `tr` and `dr` are populated, with the task already `Create`d and `Start`ed.

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/pipeline/ -run 'FinalizeTurn' -count=1`
Expected: FAIL, `p.finalizeTurn undefined`

- [ ] **Step 3: Write minimal implementation**

Add to `internal/pipeline/pipeline_context.go`, in the state block:

```go
	// procGroup is the process handle of the turn's subprocess group, set by the first tool that
	// spawns one. finalizeTurn reaps it. Nil when the turn spawned nothing.
	procGroup *os.Process
	// stage names the stage currently executing, so an interruption record can say where the turn
	// was when cancellation reached it.
	stage string
	// finalized guards against a double close: Run defers finalizeTurn, and an early return that
	// already finalized must not write a second record.
	finalized bool
```

Create `internal/pipeline/turn_finalize.go`:

```go
// turn_finalize.go is the single place a turn ends.
//
// Run already end-brackets dedup, the session lock and the stage watchdog with defers, so those
// close on any exit. The turn's OWN closing calls did not: storeTrace, storeTurnDiagnostics and
// tasks.Complete sat on the success path, so a cancelled turn lost its trace and diagnostics at
// exactly the moment the forensic record is most wanted, left its task open, and orphaned any
// grandchild a tool had spawned.
//
// This follows the convention pipeline_run.go already states: stage methods must not defer across
// the call boundary, so Run owns the brackets.
package pipeline

import (
	"context"
	"errors"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/proc"
)

// finalizeTurn drives a turn to a terminal state. It runs on EVERY exit from Run: success, error,
// and cancellation.
//
// Ordering is deliberate. The process group is reaped first, so a subprocess cannot still be writing
// while the record is taken; trace and diagnostics are persisted before the task is completed, so
// anything reading a completed task finds its instrumentation already present.
func (p *Pipeline) finalizeTurn(ctx context.Context, pc *pipelineContext, err error) {
	if pc == nil || pc.finalized {
		return
	}
	pc.finalized = true

	reaped, reapOK := p.reapTurnProcesses(pc)

	sessionID := ""
	if pc.session != nil {
		sessionID = pc.session.ID
	}
	p.storeTrace(ctx, pc.tr, sessionID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)

	switch {
	case isInterruption(err):
		p.tasks.Interrupt(pc.taskID, err.Error())
		p.recordInterruption(ctx, pc, sessionID, err, reaped, reapOK)
	case err != nil:
		p.tasks.Fail(pc.taskID, err.Error())
	default:
		p.tasks.Complete(pc.taskID)
	}
}

// isInterruption reports whether the turn stopped because something took it away, rather than
// because it failed. Only context cancellation and deadline expiry qualify: a tool error, a guard
// trip and a provider failure are the turn's own and must stay failures.
func isInterruption(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// reapTurnProcesses kills the turn's subprocess group and reports what happened. A turn that spawned
// nothing reaps zero and succeeds.
func (p *Pipeline) reapTurnProcesses(pc *pipelineContext) (int, bool) {
	if pc.procGroup == nil {
		return 0, true
	}
	if err := proc.KillGroup(pc.procGroup); err != nil {
		log.Warn().Err(err).Str("turn", pc.turnID).
			Msg("pipeline: could not reap the turn's process group; subprocesses may have survived")
		return 0, false
	}
	return 1, true
}

// recordInterruption writes the forensic row. A write failure is logged and never propagated: the
// turn has already ended, and failing to record it must not change what the caller sees.
func (p *Pipeline) recordInterruption(ctx context.Context, pc *pipelineContext, sessionID string, cause error, reaped int, reapOK bool) {
	if p.store == nil {
		return
	}
	persistCtx, cancel := p.persistenceContext()
	defer cancel()
	if _, execErr := p.store.ExecContext(persistCtx,
		`INSERT INTO turn_interruptions
		   (id, turn_id, session_id, reason, stage, elapsed_ms, processes_reaped, reap_ok)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), pc.turnID, sessionID, cause.Error(), pc.stage,
		time.Since(pc.start).Milliseconds(), reaped, boolToInt(reapOK),
	); execErr != nil {
		log.Warn().Err(execErr).Str("turn", pc.turnID).
			Msg("pipeline: could not record the turn interruption")
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
```

Add `"os"` and `"time"` to the relevant import blocks. In `internal/pipeline/pipeline_run.go`, immediately after the existing `annotateTurnError` defer at line 66-70, add:

```go
	// Every exit path ends the turn here: success, error and cancellation alike. See
	// turn_finalize.go for why the closing calls cannot stay on the success path.
	defer func() { p.finalizeTurn(ctx, pc, err) }()
```

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/pipeline/ -run 'FinalizeTurn' -count=1 -v`
Expected: PASS on all four

Then confirm nothing regressed: `go test ./internal/pipeline/ -count=1`

The success-path `storeTrace`/`storeTurnDiagnostics`/`tasks.Complete` calls in `direct_turn_completion.go:43-45` and `pipeline_run_stages_inference.go:229-230` now run before `finalizeTurn`. Leave them: `finalizeTurn` is idempotent on the task, and `storeTrace` is the pre-existing behaviour on that path. Verify no test asserts a single trace write; if one does, remove the success-path calls and let `finalizeTurn` own them.

- [ ] **Step 5: Commit**

```bash
architext validate .
git add internal/pipeline/turn_finalize.go internal/pipeline/turn_finalize_test.go \
        internal/pipeline/pipeline_context.go internal/pipeline/pipeline_run.go \
        docs/architext/data/releases/v1-7-0.json
git commit -m "fix(pipeline): a turn ends in one place, on every exit path"
```

---

### Task 5: Tool subprocesses spawn into the turn's group

**Files:**
- Modify: `internal/agent/tools/scoped_cli.go:116` area, `internal/agent/tools/ghola.go:184`, `internal/core/script_exec.go`
- Test: `internal/pipeline/turn_finalize_test.go` (add the end-to-end reap test)

**Interfaces:**
- Consumes: `proc.InGroup` (Task 2), `pc.procGroup` (Task 4)
- Produces: nothing new

- [ ] **Step 1: Write the failing test**

Append to `internal/pipeline/turn_finalize_test.go`:

```go
// The end-to-end property: a turn that spawned a subprocess tree leaves none of it behind. This is
// the difference between cancelling a turn and merely returning from it.
func TestFinalizeTurn_ReapsTheTurnsSubprocessTree(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	// Same re-exec helper as internal/proc/group_test.go: a child that spawns its own child. No
	// shell, matching the repo idiom.
	cmd := exec.Command(os.Args[0], "-test.run=^TestGrandchildHelper$")
	cmd.Env = append(os.Environ(), "GO_PROC_GRANDCHILD_HELPER=1")
	proc.InGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	pc.procGroup = cmd.Process

	line, readErr := bufio.NewReader(stdout).ReadString('\n')
	if readErr != nil {
		t.Fatalf("could not read the grandchild pid: %v", readErr)
	}
	grandchild, convErr := strconv.Atoi(strings.TrimSpace(line))
	if convErr != nil {
		t.Fatalf("parse grandchild pid: %v", convErr)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.finalizeTurn(ctx, pc, ctx.Err())
	_, _ = cmd.Process.Wait()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !proc.IsAlive(grandchild) {
			return
		}
	}
	t.Errorf("grandchild %d survived the turn; a cancelled turn that leaves processes running has "+
		"not ended, it has only stopped being watched", grandchild)
}
```

- [ ] **Step 2: Run test to verify it fails**

Run: `go test ./internal/pipeline/ -run 'ReapsTheTurnsSubprocessTree' -count=1`
Expected: FAIL if `pc.procGroup` is not honoured; PASS already if Task 4 wired it. If it passes, that is the correct outcome and this step is satisfied.

- [ ] **Step 3: Write minimal implementation**

At each of the three exec sites, add `proc.InGroup(cmd)` immediately before `cmd.Start()` or `cmd.Run()`, with this comment at the first one:

```go
	// The turn owns this process group so a cancelled turn reaps the whole tree, not just the direct
	// child. exec.CommandContext kills only the child, which leaves a shell's children and a
	// browser's renderers running after the turn that started them has gone.
	proc.InGroup(cmd)
```

Each tool must publish its process to the turn. The tool layer has no `pipelineContext`, so thread it the way the surrounding code already threads turn state: if a turn-scoped registry is available, register there; otherwise add a `SetTurnProcess(*os.Process)` callback on the tool executor's options, set by the daemon adapter that already builds the executor per turn. Read `internal/daemon/daemon_adapters_execution.go` for how per-turn state reaches the tool layer today and follow that route rather than introducing a second one.

- [ ] **Step 4: Run test to verify it passes**

Run: `go test ./internal/pipeline/ ./internal/agent/tools/ ./internal/core/ ./internal/proc/ -count=1`
Expected: all PASS

- [ ] **Step 5: Commit**

```bash
git add internal/agent/tools/scoped_cli.go internal/agent/tools/ghola.go \
        internal/core/script_exec.go internal/pipeline/turn_finalize_test.go
git commit -m "fix(tools): a tool's subprocesses belong to the turn's process group [no-arch]"
```

---

### Task 6: Full gate

- [ ] **Step 1: Run the complete gate**

Run: `just lint && go test -timeout 20m ./...`
Expected: exit 0. `just lint` prints nothing on success.

- [ ] **Step 2: Check the ratchets specifically**

Run: `go test . -run 'TestSlopAudit|TestSlopRatchet' -count=1 -v`
Expected: all PASS. If `TestSlopRatchet_EmDashCountDoesNotGrow` fails, convert the em-dashes in the files this plan added rather than raising the budget.

- [ ] **Step 3: Verify the reap test is not flaky**

Run: `for i in 1 2 3 4 5; do go test ./internal/pipeline/ -run 'ReapsTheTurnsSubprocessTree' -count=1; done`
Expected: `ok` five times. Process reaping is timing-adjacent; one pass proves nothing.

- [ ] **Step 4: Commit any fixes**

```bash
git add -A
git commit -m "chore: gate green for turn closure and process groups [no-arch]"
```

---

## Self-Review

**Spec coverage.** This plan covers spec Part 1 only: `finalizeTurn`, the interruption record, and per-turn process groups. Spec Parts 2-6 (`bundled-whisper.cpp` and the sidecar contract, ffmpeg decoupling, the listen loop, barge-in, `camera_capture`) are separate plans, as the scope check requires. The `TurnCanceller` registry named in the spec's component table belongs to barge-in (Part 5) and is deliberately absent here: Part 1 records interruptions arriving from ordinary `ctx` cancellation, which is the present-tense defect.

**Placeholders.** None. Task 5 step 3 describes a routing decision rather than showing one line of code, because the correct route depends on how `daemon_adapters_execution.go` threads per-turn state, and inventing a second mechanism would be worse than reading the first. The instruction names the file to read and the constraint to satisfy.

**Pre-flight fix.** `TestInGroup_IsSafeOnANilCommand` originally called `proc.InGroup(nil)` and
asserted nothing. This repo's `TestSlopAudit_NoTestsThatCannotFail` rejects a test body with no
assertion, so the plan would have mandated a test the build refuses. It now asserts both the
tolerance (no panic) and the effect (`SysProcAttr` set on a real command).

**Shell avoidance.** The reaping tests re-exec the test binary (the idiom in
`internal/proc/process_test.go`) rather than invoking `sh -c`. The literal would have been safe, but
a shell invocation in a test is a pattern that gets copied to a call site where the argument is not a
literal, and this repo spawns subprocesses from tool paths that take model-supplied input.

**Type consistency.** `TaskInterrupted` and `TaskTracker.Interrupt(id, reason string)` from Task 1 are used unchanged in Task 4. `proc.InGroup` and `proc.KillGroup` from Task 2 are used unchanged in Tasks 4 and 5. The `turn_interruptions` columns written in Task 4 are a subset of those created in Task 3; the remaining columns (`tools_completed`, `tools_in_flight`, `side_effects_committed`, `quiesced`, `quiesce_ms`) are created with defaults and populated by the barge-in plan, which is where the tool-work ledger and quiesce verification live.
