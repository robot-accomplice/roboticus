package pipeline

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"roboticus/internal/agent"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/inflight"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/proc"
	"roboticus/internal/testutil"
)

// errFinalizeFixture stands for a failure the turn produced itself, as opposed to a cancellation
// that happened TO it. The two must reach different terminal task states.
var errFinalizeFixture = errors.New("the turn failed on its own")

// finalizeFixtureStage is the span the fixture leaves open, standing for the stage a cancellation
// interrupted.
const finalizeFixtureStage = "inference"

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

	task := p.inflight.Tasks.Get(pc.taskID)
	if task == nil {
		t.Fatal("the task must still be tracked")
	}
	if task.State != inflight.TaskInterrupted {
		t.Errorf("task state = %v, want TaskInterrupted", task.State)
	}
	if !tracePersisted(t, p, pc.turnID) {
		t.Error("a cancelled turn's trace must be persisted; it is the record most worth having")
	}
	if !interruptionRecorded(t, p, pc.turnID) {
		t.Error("a cancelled turn must leave an interruption record")
	}
	// Diagnostics are the OTHER half of the lost record. The trace says which stages ran; the
	// diagnostics row says what the turn was doing inside them, and a cancellation is exactly when
	// an operator asks that question.
	if !diagnosticsPersisted(t, p, pc.turnID) {
		t.Error("a cancelled turn's diagnostics must be persisted; without them the interruption record has no turn behind it")
	}
}

// A turn that yielded at a gated tool call is PARKED, not finished: agent.ErrTurnSuspended is
// neither a failure nor an interruption, and the reconciler resumes the same turn after approval.
// Finalizing it would fail the task of a turn that is still running, seal a terminal trace row for
// it and flush its diagnostics mid-turn, so the resumed turn would run behind a record that already
// says it ended. finalizeTurn must do NOTHING at all here.
func TestFinalizeTurn_SuspendedTurnIsNotFinalized(t *testing.T) {
	p, pc := newFinalizeFixture(t)
	// Wrapped, because the sentinel reaches Run through the guard chain and the scheduler stage
	// rather than bare.
	suspended := fmt.Errorf("gated tool call: %w", agent.ErrTurnSuspended)

	p.finalizeTurn(context.Background(), pc, suspended)

	task := p.inflight.Tasks.Get(pc.taskID)
	if task == nil {
		t.Fatal("the task must still be tracked")
	}
	if task.State != inflight.TaskRunning {
		t.Errorf("task state = %v, want TaskRunning: a parked turn has not ended, so its task must not be moved to a terminal state",
			task.State)
	}
	if interruptionRecorded(t, p, pc.turnID) {
		t.Error("a parked turn was not interrupted; recording one would put a terminal forensic row on a turn that is still running")
	}
	if tracePersisted(t, p, pc.turnID) {
		t.Error("a parked turn's trace must stay open; sealing it here loses everything the resumed turn does")
	}
	if pc.finalized {
		t.Error("a parked turn must stay finalizable: the resumed turn still has to close it")
	}
}

func TestFinalizeTurn_SuccessfulTurnCompletesItsTask(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	p.finalizeTurn(context.Background(), pc, nil)

	task := p.inflight.Tasks.Get(pc.taskID)
	if task == nil {
		t.Fatal("the task must still be tracked")
	}
	if task.State != inflight.TaskCompleted {
		t.Errorf("task state = %v, want TaskCompleted", task.State)
	}
	if interruptionRecorded(t, p, pc.turnID) {
		t.Error("a successful turn must not leave an interruption record")
	}
}

func TestFinalizeTurn_FailedTurnFailsItsTask(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	p.finalizeTurn(context.Background(), pc, errFinalizeFixture)

	task := p.inflight.Tasks.Get(pc.taskID)
	if task == nil {
		t.Fatal("the task must still be tracked")
	}
	if task.State != inflight.TaskFailed {
		t.Errorf("task state = %v, want TaskFailed: a failure is the task's own, not an interruption",
			task.State)
	}
	if interruptionRecorded(t, p, pc.turnID) {
		t.Error("a turn that failed on its own must not be recorded as interrupted")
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

// A success path that already stored the turn's trace must not get a SECOND pipeline_traces row when
// the deferred finalizeTurn runs behind it. pipeline_traces has no uniqueness on turn_id and
// storeTrace inserts with a fresh id, so an unguarded second write is a duplicate row, not an
// update -- and a duplicate makes every per-turn trace query ambiguous about which row is the turn.
func TestFinalizeTurn_DoesNotDuplicateATraceAlreadyStored(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	p.storeTurnTrace(context.Background(), pc, nil)
	p.finalizeTurn(context.Background(), pc, nil)

	if n := traceCount(t, p, pc.turnID); n != 1 {
		t.Errorf("pipeline_traces rows = %d, want 1", n)
	}
}

// An interruption record must state explicitly whether the reap and the quiesce succeeded. Both
// columns are NOT NULL DEFAULT 1, so a row that omits them silently claims success -- which is a lie
// about exactly the failure the record exists to surface.
func TestFinalizeTurn_InterruptionRecordStatesReapAndQuiesceExplicitly(t *testing.T) {
	p, pc := newFinalizeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p.finalizeTurn(ctx, pc, ctx.Err())

	var reapOK, quiesced int
	var stage, reason string
	if err := p.store.QueryRowContext(context.Background(),
		`SELECT reap_ok, quiesced, stage, reason FROM turn_interruptions WHERE turn_id = ?`,
		pc.turnID,
	).Scan(&reapOK, &quiesced, &stage, &reason); err != nil {
		t.Fatalf("read interruption record: %v", err)
	}
	if reapOK != 1 {
		t.Errorf("reap_ok = %d, want 1: a turn that spawned nothing reaped cleanly", reapOK)
	}
	if quiesced != 1 {
		t.Errorf("quiesced = %d, want 1: a turn with no processes and no in-flight tools reaps and quiesces immediately, and the column is written explicitly rather than inherited from the DEFAULT", quiesced)
	}
	if stage != finalizeFixtureStage {
		t.Errorf("stage = %q, want %q: the stage is how an audit finds which stage was running when cancellation arrived",
			stage, finalizeFixtureStage)
	}
	if reason != context.Canceled.Error() {
		t.Errorf("reason = %q, want %q", reason, context.Canceled.Error())
	}
}

// THE DEFECT (double-completion). Every success stage ends the task itself, and Run now ALSO defers
// finalizeTurn, which reaches endTurnTask a second time on the very same turn. Without a once-only
// guard the deferred call re-runs the terminal transition on literally every successful turn,
// bumping CompletedAt past the real completion and, worse, re-transitioning the task if the deferred
// err differs from the stage's. This pins the guard: after a success stage completed the task, a
// second endTurnTask handed a DISCRIMINATING interruption error must leave the task exactly as the
// success stage left it. Removing the pc.taskEnded guard flips TaskCompleted -> TaskInterrupted -> RED.
func TestEndTurnTask_EndsTaskExactlyOncePerTurn(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	// The success stage (completeDirectTurn / stagePostInference) moves the task terminally.
	p.endTurnTask(pc, nil)
	if task := p.inflight.Tasks.Get(pc.taskID); task == nil || task.State != inflight.TaskCompleted {
		t.Fatalf("a success stage must complete its task; got %v", task)
	}

	// The deferred finalizeTurn reaches endTurnTask again on the same turn. The interruption error is
	// the discriminator: a missing guard re-transitions the already-completed task and the flip is
	// observable in state, not just in a timestamp a unit test cannot see move without sleeping.
	p.endTurnTask(pc, context.Canceled)
	if task := p.inflight.Tasks.Get(pc.taskID); task.State != inflight.TaskCompleted {
		t.Errorf("task state = %v, want TaskCompleted: once a turn's task has ended, the deferred finalizeTurn must not end it a second time", task.State)
	}
}

// THE WIRING for double-completion. A successful turn drives completeDirectTurn (or stagePostInference),
// which ends the task, and Run's deferred finalizeTurn then runs behind it with a nil err. This pins
// that the second, deferred completion is a no-op: it must not leave a duplicate interruption record
// and must not reopen the finalized turn's task. Driven through finalizeTurn twice the way Run's
// success path plus its defer do.
func TestFinalizeTurn_SuccessThenDeferredFinalizeEndsTaskOnce(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	// The success stage completed the task before returning.
	p.endTurnTask(pc, nil)
	// Run's deferred finalizeTurn then runs on the nil (success) err.
	p.finalizeTurn(context.Background(), pc, nil)

	task := p.inflight.Tasks.Get(pc.taskID)
	if task == nil || task.State != inflight.TaskCompleted {
		t.Fatalf("a successful turn's task must stay Completed after the deferred finalize; got %v", task)
	}
	if interruptionRecorded(t, p, pc.turnID) {
		t.Error("a successful turn's deferred finalize must not record an interruption")
	}
}

// cancellingExecutor cancels the run's own context from inside inference, the way an operator
// stopping a turn mid-flight does. A context cancelled BEFORE Run is a different test: the run then
// dies in session resolution, before a turn exists, and the resulting record cannot be tied to any
// turn.
type cancellingExecutor struct{ cancel context.CancelFunc }

func (e *cancellingExecutor) RunLoop(ctx context.Context, _ *Session) (string, int, error) {
	e.cancel()
	return "", 0, ctx.Err()
}

// THE WIRING. Every other test in this file calls finalizeTurn directly, so deleting Run's
// `defer func() { p.finalizeTurn(ctx, pc, err) }()` would restore the original defect with all of
// them still green: the function would be correct and never called. This test drives the real
// pipeline, so it is the one that fails when the defer goes.
func TestRun_CancelledTurnRecordsItsInterruptionThroughRun(t *testing.T) {
	store := testutil.TempStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := New(PipelineDeps{Store: store, Executor: &cancellingExecutor{cancel: cancel}})

	_, err := p.Run(ctx, PresetAPI(), Input{
		Content: "what is the capital of France and why does it matter",
		AgentID: "test",
	})

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("run error = %v, want it to carry context.Canceled", err)
	}
	_, turnID, ok := turndiag.TurnIdentity(err)
	if !ok || turnID == "" {
		t.Fatalf("the run must name the turn it cancelled; turndiag.TurnIdentity gave (%q, %v)", turnID, ok)
	}
	if !interruptionRecorded(t, p, turnID) {
		t.Error("Run must record the interruption of a turn cancelled mid-flight; it does so only because Run defers finalizeTurn")
	}
}

// blockingCancelExecutor closes started when it begins, then blocks on the run context until it is
// cancelled from outside -- the shape a turn in flight has when a barge-in arrives. It returns the
// context error so the run finalizes as an interruption.
type blockingCancelExecutor struct{ started chan struct{} }

func (e *blockingCancelExecutor) RunLoop(ctx context.Context, _ *Session) (string, int, error) {
	close(e.started)
	<-ctx.Done()
	return "", 0, ctx.Err()
}

// THE REGISTRY WIRING. Run registers the run's cancel keyed by the turn id once stage 6 has minted
// it, and clears it in finalizeTurn. This test drives the real pipeline: a turn blocks in flight, a
// caller cancels it by id through the shared registry, and the run stops with context.Canceled. After
// finalize the entry is gone, so a late barge-in racing the turn's own end is a no-op. Removing the
// Register call leaves Cancel unable to find the turn (RED on the first assert); removing the Clear
// leaves the late Cancel returning true (RED on the last).
func TestRun_TurnCancellerCancelsInFlightThenClearsOnFinalize(t *testing.T) {
	store := testutil.TempStore(t)
	ex := &blockingCancelExecutor{started: make(chan struct{})}
	p := New(PipelineDeps{Store: store, Executor: ex})
	turnID := db.NewID()

	runErr := make(chan error, 1)
	go func() {
		_, err := p.Run(context.Background(), PresetAPI(), Input{
			Content: "what is the capital of France and why does it matter",
			AgentID: "test",
			TurnID:  turnID,
		})
		runErr <- err
	}()

	<-ex.started
	if !p.TurnCanceller().Cancel(turnID) {
		t.Fatal("an in-flight turn must be registered under its id so a barge-in can cancel it")
	}

	err := <-runErr
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelling the registered turn must stop the run with context.Canceled, got %v", err)
	}
	if p.TurnCanceller().Cancel(turnID) {
		t.Error("finalizeTurn must clear the turn's entry so a Cancel arriving after the turn ended is a no-op")
	}
	if !interruptionRecorded(t, p, turnID) {
		t.Error("a cancelled in-flight turn must still leave its interruption record")
	}
}

// errPanicFixture is the value a stage panics with. It is compared by identity after the panic
// re-propagates, so the test can prove the ORIGINAL panic reached Run's caller unchanged.
var errPanicFixture = errors.New("stage exploded")

// panickingExecutor panics from inside inference, standing for any stage that crashes mid-turn -- a
// nil map write, an out-of-range index, a failed type assertion. The panic reaches Run through the
// same call path the cancellingExecutor's error does.
type panickingExecutor struct{}

func (e *panickingExecutor) RunLoop(_ context.Context, _ *Session) (string, int, error) {
	panic(errPanicFixture)
}

// THE DEFECT (IMPORTANT 1). Run defers finalizeTurn on the named return err. A panicking stage never
// reaches its `outcome, err = ...` assignment, so err is still nil while the stack unwinds; the
// deferred finalizeTurn then takes the success branch and calls tasks.Complete -- recording the most
// abnormal ending there is, a crash, as the cleanest. This test drives the real pipeline through a
// panic and pins all three required outcomes: the panic still propagates, the task is FAILED (not
// completed, not interrupted -- a panic is a failure, not a cancellation), and no interruption row
// is written.
func TestRun_PanickingStageIsRecordedAsFailedNotCompleted(t *testing.T) {
	store := testutil.TempStore(t)
	p := New(PipelineDeps{Store: store, Executor: &panickingExecutor{}})

	// The panic must propagate to Run's caller. Removing Run's `panic(r)` re-panic (swallowing it)
	// makes recovered nil here -> RED.
	recovered := func() (rec any) {
		defer func() { rec = recover() }()
		_, _ = p.Run(context.Background(), PresetAPI(), Input{
			Content: "what is the capital of France and why does it matter",
			AgentID: "test",
		})
		return nil
	}()
	if recovered == nil {
		t.Fatal("a panicking stage must re-propagate its panic to Run's caller; the daemon's request-boundary recovery relies on seeing it")
	}
	if recovered != error(errPanicFixture) {
		t.Fatalf("re-panic value = %v, want the original panic %v unchanged", recovered, errPanicFixture)
	}

	// Exactly one task was created inside Run; read it directly from the tracker (same-package test).
	var got *inflight.Task
	for _, tsk := range p.inflight.Tasks.All() {
		got = tsk
	}
	if got == nil {
		t.Fatal("Run must have created a task before the panicking inference stage")
	}
	// Feeding finalizeTurn a nil err (no recover) completes the task; feeding it a
	// context.Canceled-shaped error interrupts it. Only a synthesized non-interruption failure
	// leaves it FAILED. Either mutation -> RED.
	if got.State != inflight.TaskFailed {
		t.Errorf("task state = %v, want TaskFailed: a panic is the turn's own crash, not a clean completion and not a cancellation", got.State)
	}
	// A panic classified as an interruption would leave a turn_interruptions row. Synthesizing a
	// context.Canceled here instead of a plain failure -> RED.
	if n := totalRows(t, p, "turn_interruptions"); n != 0 {
		t.Errorf("turn_interruptions rows = %d, want 0: a panic is a failure, not an interruption", n)
	}
}

// newFinalizeFixture builds a Pipeline over a real store with a task already created and started,
// and a pipelineContext carrying everything finalizeTurn reads.
func newFinalizeFixture(t *testing.T) (*Pipeline, *pipelineContext) {
	t.Helper()
	store := testutil.TempStore(t)
	sess := NewSession(db.NewID(), "agent-finalize", "finalize")
	turnID := db.NewID()
	taskID := db.NewID()

	p := &Pipeline{store: store, inflight: inflight.Trackers{Tasks: inflight.NewTaskTracker()}}
	p.inflight.Tasks.Create(taskID, sess.ID, "finalize fixture turn")
	p.inflight.Tasks.Start(taskID, turnID)

	pc := &pipelineContext{
		cfg:       Config{ChannelLabel: "test"},
		start:     time.Now(),
		tr:        trace.NewTraceRecorder(),
		dr:        turndiag.NewTurnDiagnosticsRecorder(sess.ID, turnID, "test"),
		session:   sess,
		turnID:    turnID,
		taskID:    taskID,
		procGroup: proc.NewTurnGroup(),
	}
	// A turn cancelled mid-stage still has that stage's span open. Opening one here is what makes
	// the recorded stage observable at all.
	pc.tr.BeginSpan(finalizeFixtureStage)
	return p, pc
}

// THE DEFECT (IMPORTANT 2), pinned at the unit. finalizeTurn runs on aborts that return BEFORE stage
// 6 turn creation -- validation, injection defense, dedup, message storage, and pre-turn
// cancellation -- and at that point pc.turnID is unset. Without a guard, storeTurnTrace writes a
// pipeline_traces row and (for a cancellation) recordInterruption writes a turn_interruptions row,
// both carrying an empty turn_id and session_id: junk rows that escape deleteSessionCascade. This
// fixture is a post-dedup, pre-turn abort -- a real task exists, but no turn -- cancelled. Deleting
// the `if pc.turnID == ""` guard in finalizeTurn makes both counts nonzero -> RED.
func TestFinalizeTurn_PreTurnAbortWritesNoJunkRows(t *testing.T) {
	store := testutil.TempStore(t)
	taskID := db.NewID()
	p := &Pipeline{store: store, inflight: inflight.Trackers{Tasks: inflight.NewTaskTracker()}}
	p.inflight.Tasks.Create(taskID, "sess-preturn", "pre-turn abort")

	// No turnID and no session: the turn was never created. taskID is set because dedup (stage 3)
	// runs before turn creation (stage 6).
	pc := &pipelineContext{
		cfg:       Config{ChannelLabel: "test"},
		start:     time.Now(),
		tr:        trace.NewTraceRecorder(),
		dr:        turndiag.NewTurnDiagnosticsRecorder("", "", "test"),
		taskID:    taskID,
		procGroup: proc.NewTurnGroup(),
	}

	p.finalizeTurn(context.Background(), pc, context.Canceled)

	if n := totalRows(t, p, "pipeline_traces"); n != 0 {
		t.Errorf("pipeline_traces rows = %d, want 0: an abort before turn creation has no turn to trace", n)
	}
	if n := totalRows(t, p, "turn_interruptions"); n != 0 {
		t.Errorf("turn_interruptions rows = %d, want 0: an empty-turn_id interruption row is junk that violates one-row-per-interrupted-turn", n)
	}
	// The task, unlike the turn, does exist and must still reach a terminal state.
	task := p.inflight.Tasks.Get(taskID)
	if task == nil || task.State != inflight.TaskInterrupted {
		t.Errorf("task state = %v, want TaskInterrupted: a task created before the abort must still be closed", task)
	}
}

// THE WIRING for IMPORTANT 2. Driving the real pipeline with empty content aborts in stage 1
// validation, before any task (stage 3) or turn (stage 6) exists. finalizeTurn must write nothing.
// Deleting the `if pc.turnID == ""` guard makes storeTurnTrace write a pipeline_traces row with an
// empty turn_id -> RED.
func TestRun_ValidationAbortBeforeTurnWritesNoTrace(t *testing.T) {
	store := testutil.TempStore(t)
	p := New(PipelineDeps{Store: store})

	_, err := p.Run(context.Background(), PresetAPI(), Input{Content: "", AgentID: "test"})
	if err == nil {
		t.Fatal("empty content must fail validation")
	}
	if n := totalRows(t, p, "pipeline_traces"); n != 0 {
		t.Errorf("pipeline_traces rows = %d, want 0: a validation abort has no turn to trace", n)
	}
	if n := totalRows(t, p, "turn_interruptions"); n != 0 {
		t.Errorf("turn_interruptions rows = %d, want 0", n)
	}
}

func totalRows(t *testing.T, p *Pipeline, table string) int {
	t.Helper()
	var n int
	if err := p.store.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func tracePersisted(t *testing.T, p *Pipeline, turnID string) bool {
	t.Helper()
	return traceCount(t, p, turnID) > 0
}

func traceCount(t *testing.T, p *Pipeline, turnID string) int {
	t.Helper()
	return countRows(t, p, `SELECT COUNT(*) FROM pipeline_traces WHERE turn_id = ?`, turnID)
}

func diagnosticsPersisted(t *testing.T, p *Pipeline, turnID string) bool {
	t.Helper()
	return countRows(t, p, `SELECT COUNT(*) FROM turn_diagnostics WHERE turn_id = ?`, turnID) > 0
}

func interruptionRecorded(t *testing.T, p *Pipeline, turnID string) bool {
	t.Helper()
	return interruptionCount(t, p, turnID) > 0
}

func interruptionCount(t *testing.T, p *Pipeline, turnID string) int {
	t.Helper()
	return countRows(t, p, `SELECT COUNT(*) FROM turn_interruptions WHERE turn_id = ?`, turnID)
}

func countRows(t *testing.T, p *Pipeline, query, turnID string) int {
	t.Helper()
	var n int
	if err := p.store.QueryRowContext(context.Background(), query, turnID).Scan(&n); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return n
}

// KOP-435 keeps the finalize writes independent on purpose. The trace, the diagnostics and the
// interruption record are three separate views of one turn; a failure in one must not take the
// others with it. One transaction around them would turn a single bad write into a turn with no
// record at all. This pins that each write lands alone.
func TestFinalizeTurn_TraceWriteFailureKeepsTheOtherRecords(t *testing.T) {
	p, pc := newFinalizeFixture(t)
	if _, err := p.store.ExecContext(context.Background(),
		`CREATE TRIGGER fail_trace BEFORE INSERT ON pipeline_traces BEGIN SELECT RAISE(ABORT, 'trace refused'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p.finalizeTurn(ctx, pc, ctx.Err())

	if tracePersisted(t, p, pc.turnID) {
		t.Fatal("trace persisted although the trigger refused it; the test setup is wrong")
	}
	if !diagnosticsPersisted(t, p, pc.turnID) {
		t.Error("diagnostics lost with the trace: the finalize writes must stay independent")
	}
	if !interruptionRecorded(t, p, pc.turnID) {
		t.Error("interruption record lost with the trace: the finalize writes must stay independent")
	}
	if task := p.inflight.Tasks.Get(pc.taskID); task == nil || task.State != inflight.TaskInterrupted {
		t.Errorf("task = %+v, want TaskInterrupted after a trace write failure", task)
	}
}
