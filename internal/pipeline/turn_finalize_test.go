package pipeline

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"roboticus/internal/agent"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/proc"
	"roboticus/testutil"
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

	task := p.tasks.Get(pc.taskID)
	if task == nil {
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

	task := p.tasks.Get(pc.taskID)
	if task == nil {
		t.Fatal("the task must still be tracked")
	}
	if task.State != TaskRunning {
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

	task := p.tasks.Get(pc.taskID)
	if task == nil {
		t.Fatal("the task must still be tracked")
	}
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

	task := p.tasks.Get(pc.taskID)
	if task == nil {
		t.Fatal("the task must still be tracked")
	}
	if task.State != TaskFailed {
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
	if quiesced != 0 {
		t.Errorf("quiesced = %d, want 0: finalizeTurn performs no quiesce, so the row must not inherit the DEFAULT 1 that claims one", quiesced)
	}
	if stage != finalizeFixtureStage {
		t.Errorf("stage = %q, want %q: the stage is how an audit finds which stage was running when cancellation arrived",
			stage, finalizeFixtureStage)
	}
	if reason != context.Canceled.Error() {
		t.Errorf("reason = %q, want %q", reason, context.Canceled.Error())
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
	_, turnID, ok := TurnIdentity(err)
	if !ok || turnID == "" {
		t.Fatalf("the run must name the turn it cancelled; TurnIdentity gave (%q, %v)", turnID, ok)
	}
	if !interruptionRecorded(t, p, turnID) {
		t.Error("Run must record the interruption of a turn cancelled mid-flight; it does so only because Run defers finalizeTurn")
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

	p := &Pipeline{store: store, tasks: NewTaskTracker()}
	p.tasks.Create(taskID, sess.ID, "finalize fixture turn")
	p.tasks.Start(taskID, turnID)

	pc := &pipelineContext{
		cfg:       Config{ChannelLabel: "test"},
		start:     time.Now(),
		tr:        NewTraceRecorder(),
		dr:        NewTurnDiagnosticsRecorder(sess.ID, turnID, "test"),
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

// --- reaping the turn's subprocess tree -------------------------------------------------------

const (
	grandchildHelperEnv  = "GO_PIPELINE_GRANDCHILD_HELPER"
	grandchildSleeperEnv = "GO_PIPELINE_GRANDCHILD_SLEEPER"
	orphanMakerEnv       = "GO_PIPELINE_ORPHAN_MAKER"
	// orphanPIDPrefix tags the one line of helper output the parent parses, so the test framework's
	// own PASS/ok lines on the same stream cannot be mistaken for a pid.
	orphanPIDPrefix = "grandchild-pid="
)

// TestGrandchildHelper is not a real test: it is re-exec'd as a child that spawns its OWN child and
// prints that grandchild's pid, then stays alive. This is the repo's established helper-process
// idiom (internal/proc/group_test.go, internal/proc/process_test.go); no shell is involved.
func TestGrandchildHelper(t *testing.T) {
	if os.Getenv(grandchildHelperEnv) == "" {
		return
	}
	grandchild := exec.Command(os.Args[0], "-test.run=^TestGrandchildSleeper$")
	grandchild.Env = append(os.Environ(), grandchildSleeperEnv+"=1")
	if err := grandchild.Start(); err != nil {
		os.Exit(2)
	}
	_, _ = os.Stdout.WriteString(strconv.Itoa(grandchild.Process.Pid) + "\n")
	_ = grandchild.Wait()
}

// TestGrandchildSleeper is the grandchild: it blocks until killed.
func TestGrandchildSleeper(t *testing.T) {
	if os.Getenv(grandchildSleeperEnv) == "" {
		return
	}
	select {}
}

// TestOrphanMakerHelper is the OTHER shape a tool leaves behind, and the one a per-command
// cancellation cannot catch: a child that spawns a long-lived process and then EXITS normally. The
// tool call returns successfully, exec's context-cancel never fires because there is nothing left to
// cancel, and the grandchild runs on. Only something that outlives the tool call -- the turn -- can
// still reap it.
func TestOrphanMakerHelper(t *testing.T) {
	if os.Getenv(orphanMakerEnv) == "" {
		return
	}
	grandchild := exec.Command(os.Args[0], "-test.run=^TestGrandchildSleeper$")
	grandchild.Env = append(os.Environ(), grandchildSleeperEnv+"=1")
	if err := grandchild.Start(); err != nil {
		os.Exit(2)
	}
	_, _ = os.Stdout.WriteString(orphanPIDPrefix + strconv.Itoa(grandchild.Process.Pid) + "\n")
}

// The end-to-end property: a turn that spawned a subprocess tree leaves none of it behind. This is
// the difference between cancelling a turn and merely returning from it.
func TestFinalizeTurn_ReapsTheTurnsSubprocessTree(t *testing.T) {
	p, pc := newFinalizeFixture(t)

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
	pc.procGroup.Add(cmd.Process)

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

	requireDead(t, grandchild, "the turn")
}

// A turn runs SEVERAL tools. If the turn keeps only one process handle, the second tool to spawn
// evicts the first and that first tree becomes unreapable -- the same orphaning one level up. Both
// trees must die.
func TestFinalizeTurn_ReapsEveryToolsTree(t *testing.T) {
	p, pc := newFinalizeFixture(t)

	first := startGrandchildHelper(t, pc.procGroup)
	second := startGrandchildHelper(t, pc.procGroup)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.finalizeTurn(ctx, pc, ctx.Err())

	requireDead(t, first, "the first tool's tree")
	requireDead(t, second, "the second tool's tree")
}

// orphaningExecutor stands for a tool: it runs a real subprocess through the production runner
// (core.OSProcessRunner, the one scoped_cli and the skills script path both reach), and that
// subprocess leaves a grandchild behind. It records the grandchild's pid so the test can ask whether
// the turn reaped it.
type orphaningExecutor struct {
	grandchild int
	runErr     error
}

func (e *orphaningExecutor) RunLoop(ctx context.Context, _ *Session) (string, int, error) {
	stdout, _, err := core.OSProcessRunner{}.Run(ctx, os.Args[0],
		[]string{"-test.run=^TestOrphanMakerHelper$"}, "",
		append(os.Environ(), orphanMakerEnv+"=1"))
	if err != nil {
		e.runErr = err
		return "the tool failed", 1, nil
	}
	e.grandchild = pidFromHelperOutput(string(stdout))
	return "the tool ran", 1, nil
}

// THE WIRING. TestFinalizeTurn_ReapsTheTurnsSubprocessTree puts the process on the turn by hand, so
// it stays green even if no tool ever publishes one -- which is exactly the state this task found:
// a reap path with no writer, correct and never reached. This test spawns through the production
// runner with the turn's own context, so it fails when the tool layer does not join the turn's
// group, and it is the one that proves the route end to end.
func TestRun_ReapsAGrandchildATooLeftBehind(t *testing.T) {
	store := testutil.TempStore(t)
	ex := &orphaningExecutor{}
	p := New(PipelineDeps{Store: store, Executor: ex})

	if _, err := p.Run(context.Background(), PresetAPI(), Input{
		Content: "what is the capital of France and why does it matter",
		AgentID: "test",
	}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if ex.runErr != nil {
		t.Skipf("cannot run a helper process on this host: %v", ex.runErr)
	}
	if ex.grandchild == 0 {
		t.Fatal("setup: the tool subprocess did not report a grandchild pid, so the test proves nothing")
	}

	requireDead(t, ex.grandchild, "the turn")
}

// startGrandchildHelper starts a helper subprocess in its own group, registers it with the turn, and
// returns the pid of the grandchild it spawned.
func startGrandchildHelper(t *testing.T, group *proc.TurnGroup) int {
	t.Helper()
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
	group.Add(cmd.Process)
	t.Cleanup(func() { _ = proc.KillGroup(cmd.Process); _, _ = cmd.Process.Wait() })

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("could not read the grandchild pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("parse grandchild pid %q: %v", line, err)
	}
	return pid
}

// pidFromHelperOutput picks the tagged pid line out of a test binary's stdout, which also carries
// the framework's own PASS/ok lines. 0 means the helper never reported one.
func pidFromHelperOutput(out string) int {
	for _, line := range strings.Split(out, "\n") {
		rest, found := strings.CutPrefix(strings.TrimSpace(line), orphanPIDPrefix)
		if !found {
			continue
		}
		if pid, err := strconv.Atoi(rest); err == nil {
			return pid
		}
	}
	return 0
}

// requireDead polls until the process is gone. Polling rather than sleeping answers as soon as the
// kernel has reaped, and a fixed wait is forbidden in this repo's tests.
func requireDead(t *testing.T, pid int, reaper string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !proc.IsAlive(pid) {
			return
		}
	}
	t.Errorf("process %d survived %s; a turn that leaves processes running has not ended, it has "+
		"only stopped being watched", pid, reaper)
}
