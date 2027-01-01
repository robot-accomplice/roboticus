package proc_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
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

	waitForRegistered(t, g)
	if _, err := g.Reap(); err != nil {
		t.Fatalf("Reap: %v", err)
	}

	// RunInTurn returning is the assertion, and it is not racy either way round: the reap either
	// finds the registration and kills the child, or lands first and the registration then arrives
	// on a reaped group, which kills it on the spot. If RunInTurn never registered at all, the
	// helper blocks forever and this waits out the deadline.
	select {
	case err := <-done:
		t.Logf("RunInTurn returned after the reap: %v", err) // the killed child is expected to fail it
	case <-time.After(exitDeadline):
		t.Fatal("RunInTurn did not return after the turn reaped; its child was never registered with the turn")
	}
}

// The shape a per-command context cancel cannot reach: the child spawns something long-lived and
// then EXITS NORMALLY, so by the time anyone would cancel there is no command left to cancel. Only a
// kill aimed at the GROUP still reaches the grandchild, and RunInTurn must do it when Wait returns
// rather than hand the handle to the turn -- the turn's Reap fires on a pid the kernel has already
// released, and on the CLI path (no turn bound) nothing fires at all.
//
// Note what this test does NOT do: it never calls Reap. That is the assertion.
func TestRunInTurn_ReapsTheGroupAsSoonAsTheCommandFinishes(t *testing.T) {
	g := proc.NewTurnGroup()
	ctx := proc.WithTurnGroup(context.Background(), g)
	cmd := exec.Command(os.Args[0], "-test.run=^TestOrphanMaker$")
	cmd.Env = append(os.Environ(), orphanMakerEnv+"=1")
	var out bytes.Buffer
	cmd.Stdout = &out

	if err := proc.RunInTurn(ctx, cmd); err != nil {
		t.Skipf("cannot run a helper process on this host: %v", err)
	}

	grandchild := pidFromHelperOutput(out.String())
	if grandchild == 0 {
		t.Fatal("setup: the helper never reported a grandchild pid, so this test proves nothing")
	}
	// A FAILING run is exactly the run that leaves the grandchild alive, so the cleanup that matters
	// is the one for the case the assertion below rejects.
	t.Cleanup(func() {
		if p, err := os.FindProcess(grandchild); err == nil {
			_ = p.Kill()
		}
	})

	deadline := time.Now().Add(exitDeadline)
	for time.Now().Before(deadline) {
		if !proc.IsAlive(grandchild) {
			return
		}
	}
	t.Errorf("grandchild %d was still alive after RunInTurn returned; the command it belonged to is "+
		"finished, so nothing but the group kill can ever reach it again", grandchild)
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

const (
	orphanMakerEnv = "GO_PROC_ORPHAN_MAKER"
	// orphanPIDPrefix tags the one line of helper output the parent parses, so the test framework's
	// own PASS/ok lines on the same stream cannot be mistaken for a pid.
	orphanPIDPrefix = "grandchild-pid="
)

// TestOrphanMaker is not a real test: it is re-exec'd as a child that spawns its OWN child, reports
// that grandchild's pid and then EXITS, leaving the grandchild running. Its stdout is the parent's;
// the grandchild's is left nil so os/exec gives it the null device, or the parent's Wait would block
// on a pipe the grandchild holds open forever.
func TestOrphanMaker(t *testing.T) {
	if os.Getenv(orphanMakerEnv) == "" {
		return
	}
	grandchild := exec.Command(os.Args[0], "-test.run=^TestGrandchildSleeper$")
	grandchild.Env = append(os.Environ(), "GO_PROC_GRANDCHILD_SLEEPER=1")
	if err := grandchild.Start(); err != nil {
		os.Exit(2)
	}
	_, _ = os.Stdout.WriteString(orphanPIDPrefix + strconv.Itoa(grandchild.Process.Pid) + "\n")
}

// pidFromHelperOutput picks the tagged pid line out of a test binary's stdout, which also carries the
// framework's own PASS/ok lines. 0 means the helper never reported one.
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

// startSleeperInGroup starts a blocking helper in its own group and registers it with g.
func startSleeperInGroup(t *testing.T, g *proc.TurnGroup) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestGrandchildSleeper$")
	cmd.Env = append(os.Environ(), "GO_PROC_GRANDCHILD_SLEEPER=1")
	if err := proc.StartInGroup(cmd); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	t.Cleanup(func() { _ = proc.KillGroup(cmd.Process); _, _ = cmd.Process.Wait() })
	g.Add(cmd.Process)
	return cmd
}

// waitForRegistered blocks until RunInTurn has registered its child with the group.
//
// It used to poll cmd.Process, and its comment claimed that stopped a test reading cmd.Process
// before Start returned. It was the racy read: exec's Start writes that field on the goroutine
// running the command, so polling it from the test goroutine IS the data race, and `go test -race`
// (what ci.yml and `just test` run) failed on it. A plain `go test ./...` never saw it.
//
// Registration is also the condition the test actually depends on: it reaps through the group next,
// and a pid that exec has assigned but RunInTurn has not yet registered is invisible to a reap.
func waitForRegistered(t *testing.T, g *proc.TurnGroup) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.After(exitDeadline)
	for g.Registered() == 0 {
		select {
		case <-deadline:
			t.Fatal("RunInTurn never registered the child with the turn group")
		case <-tick.C:
		}
	}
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

// A turn quiesces only once its in-flight tool executions have RETURNED, not merely once the process
// was killed. WaitQuiesced polls the in-flight count: it reports drained when the count is zero and
// refuses (within the deadline) while an execution is still marked in flight. This is the mechanism a
// cancelled turn's finalize uses to tell a settled interruption from an incident.
func TestTurnGroup_WaitQuiescedTracksInFlightExecutions(t *testing.T) {
	g := proc.NewTurnGroup()

	// Nothing in flight: quiesces immediately.
	if drained, _ := g.WaitQuiesced(exitDeadline); !drained {
		t.Fatal("an empty group must quiesce immediately")
	}

	// One execution in flight and never returning: WaitQuiesced must refuse within a bounded wait
	// rather than block forever. A zero deadline checks once.
	g.EnterInFlight()
	if drained, _ := g.WaitQuiesced(0); drained {
		t.Fatal("a group with an in-flight execution must not report quiesced")
	}

	// The execution returns: quiesce is now confirmed, and the reported duration is real.
	g.ExitInFlight()
	drained, elapsed := g.WaitQuiesced(exitDeadline)
	if !drained {
		t.Fatal("once every execution has returned the group must quiesce")
	}
	if elapsed < 0 {
		t.Fatalf("quiesce duration must be non-negative, got %v", elapsed)
	}
}
