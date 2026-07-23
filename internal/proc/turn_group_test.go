package proc_test

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"roboticus/internal/proc"
)

// A turn runs several tools. Holding one process handle means the second tool to spawn evicts the
// first, and that first tree is then reapable by nobody -- the orphaning the group work exists to
// prevent, moved one level up. Both must die.
func TestTurnGroup_ReapsEveryProcessItWasGiven(t *testing.T) {
	g := proc.NewTurnGroup()
	first := startSleeperInGroup(t, g)
	second := startSleeperInGroup(t, g)

	reaped, err := g.Reap()
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if reaped != 2 {
		t.Errorf("reaped = %d, want 2: both trees were live, so both kills landed", reaped)
	}
	requireExits(t, first)
	requireExits(t, second)
}

// Most of a turn's subprocesses have already exited by the time the turn ends; their handles are
// kept only in case a grandchild is still alive in the same group. Reporting each of those as a
// failed reap would make the turn's interruption record claim a reap failure on nearly every turn,
// which is a lie about the one field that exists to report a real one.
func TestTurnGroup_AnAlreadyFinishedProcessIsNotAReapFailure(t *testing.T) {
	g := proc.NewTurnGroup()
	cmd := startSleeperInGroup(t, g)
	if err := proc.KillGroup(cmd.Process); err != nil {
		t.Fatalf("setup kill: %v", err)
	}
	requireExits(t, cmd)

	reaped, err := g.Reap()
	if err != nil {
		t.Errorf("Reap = %v, want nil: a group with nothing left in it is not a failed reap", err)
	}
	if reaped != 0 {
		t.Errorf("reaped = %d, want 0: nothing was left to kill, so nothing was reaped", reaped)
	}
}

// A turn that spawned nothing must reap cleanly, or every uneventful interruption record would
// claim a reap failure.
func TestTurnGroup_AnEmptyTurnReapsCleanly(t *testing.T) {
	reaped, err := proc.NewTurnGroup().Reap()
	if err != nil || reaped != 0 {
		t.Errorf("Reap() = (%d, %v), want (0, nil)", reaped, err)
	}
}

// A process handed over after the turn already reaped must not simply be stored: nothing will ever
// look at that slice again, so storing it is exactly the unreapable process this type exists to
// make impossible.
func TestTurnGroup_AProcessArrivingAfterTheReapIsStillKilled(t *testing.T) {
	g := proc.NewTurnGroup()
	if _, err := g.Reap(); err != nil {
		t.Fatalf("Reap: %v", err)
	}

	cmd := startSleeperInGroup(t, g)

	requireExits(t, cmd)
}

// RunInTurn is the single call each exec site makes, so it must do BOTH halves: group the child and
// register it. A command that is grouped but unregistered is reapable by nobody, and the only way to
// see the difference is to reap through the turn and watch the run return.
func TestRunInTurn_RegistersTheChildWithTheTurn(t *testing.T) {
	g := proc.NewTurnGroup()
	ctx := proc.WithTurnGroup(context.Background(), g)
	cmd := exec.Command(os.Args[0], "-test.run=^TestGrandchildSleeper$")
	cmd.Env = append(os.Environ(), "GO_PROC_GRANDCHILD_SLEEPER=1")

	done := make(chan error, 1)
	go func() { done <- proc.RunInTurn(ctx, cmd) }()

	waitForStart(t, cmd)
	if _, err := g.Reap(); err != nil {
		t.Fatalf("Reap: %v", err)
	}

	// RunInTurn returning is the assertion, and it is not racy either way round: the reap either
	// finds the registration and kills the child, or lands first and the registration then arrives
	// on a reaped group, which kills it on the spot. If RunInTurn never registered at all, the
	// helper blocks forever and this waits out the deadline.
	select {
	case <-done:
	case <-time.After(exitDeadline):
		t.Fatal("RunInTurn did not return after the turn reaped; its child was never registered with the turn")
	}
}

// A ctx with no turn bound is the CLI and test posture. It must still run the command rather than
// refusing, and must not panic reaching for a group that is not there.
func TestRunInTurn_RunsWithNoTurnBound(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := proc.RunInTurn(context.Background(), cmd); err != nil {
		t.Errorf("RunInTurn with no turn bound = %v, want nil", err)
	}
}

// Tools are not guaranteed to run on one goroutine, so concurrent registration must not lose a
// process -- a lost one is an unreapable one.
func TestTurnGroup_ConcurrentAddsAreAllReaped(t *testing.T) {
	g := proc.NewTurnGroup()
	const spawns = 4
	cmds := make([]*exec.Cmd, spawns)
	var wg sync.WaitGroup
	for i := range spawns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmds[i] = startSleeperInGroup(t, g)
		}()
	}
	wg.Wait()

	reaped, err := g.Reap()
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if reaped != spawns {
		t.Errorf("reaped = %d, want %d: a registration lost to a race is a process nothing can reap", reaped, spawns)
	}
	for _, cmd := range cmds {
		requireExits(t, cmd)
	}
}

// exitDeadline bounds how long a killed process may take to be reaped before the test calls it a
// survivor.
const exitDeadline = 5 * time.Second

// startSleeperInGroup starts a blocking helper in its own group and registers it with g.
func startSleeperInGroup(t *testing.T, g *proc.TurnGroup) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestGrandchildSleeper$")
	cmd.Env = append(os.Environ(), "GO_PROC_GRANDCHILD_SLEEPER=1")
	proc.InGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	t.Cleanup(func() { _ = proc.KillGroup(cmd.Process); _, _ = cmd.Process.Wait() })
	g.Add(cmd.Process)
	return cmd
}

// waitForStart polls until the command has a started process, so a test never reads cmd.Process
// before RunInTurn's Start returned.
func waitForStart(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	deadline := time.Now().Add(exitDeadline)
	for time.Now().Before(deadline) {
		if cmd.Process != nil {
			return
		}
	}
	t.Fatal("the command never started")
}

// requireExits asserts the process actually died. It waits rather than polling IsAlive: the helper
// blocks forever on its own, so Wait returning at all is the proof that the kill landed, whereas
// IsAlive would still report a killed-but-unwaited child as running (it is a zombie until reaped)
// and the test would fail for the wrong reason.
func requireExits(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		_, _ = cmd.Process.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(exitDeadline):
		t.Errorf("process %d survived the reap", cmd.Process.Pid)
	}
}
