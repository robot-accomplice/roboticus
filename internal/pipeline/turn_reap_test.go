// Code organization: test file split from turn_finalize_test.go by responsibility (~500-line cap).
// This half covers the turn's subprocess reaping; the other half covers the turn's forensic record.
package pipeline

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"kopos/internal/core"
	"kopos/internal/proc"
	"kopos/testutil"
)

const (
	grandchildHelperEnv  = "GO_PIPELINE_GRANDCHILD_HELPER"
	grandchildSleeperEnv = "GO_PIPELINE_GRANDCHILD_SLEEPER"
	orphanMakerEnv       = "GO_PIPELINE_ORPHAN_MAKER"
	lingerPIDFileEnv     = "GO_PIPELINE_LINGER_PIDFILE"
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

// TestLingeringHelper is the subprocess a tool starts and does NOT wait for. It reports its own pid
// through a file rather than stdout, because the runner only hands stdout back when the command is
// over and this one never is. The file is renamed into place so a reader can never see half a pid.
func TestLingeringHelper(t *testing.T) {
	path := os.Getenv(lingerPIDFileEnv)
	if path == "" {
		return
	}
	tmp := path + ".partial"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		os.Exit(2)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Exit(2)
	}
	select {}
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
// subprocess leaves a grandchild behind. It records the grandchildren's pids so the test can ask
// whether every one of them was reaped.
//
// The pids ACCUMULATE. RunLoop is not called once per turn: a guard retry or a verifier retry runs
// the executor again, and a single field would silently drop the earlier grandchild from the
// assertion -- a surviving process the test would then report as reaped.
type orphaningExecutor struct {
	grandchildren []int
	runErr        error
}

func (e *orphaningExecutor) RunLoop(ctx context.Context, _ *Session) (string, int, error) {
	stdout, _, err := core.OSProcessRunner{}.Run(ctx, os.Args[0],
		[]string{"-test.run=^TestOrphanMakerHelper$"}, "",
		append(os.Environ(), orphanMakerEnv+"=1"))
	if err != nil {
		e.runErr = err
		return "the tool failed", 1, nil
	}
	if pid := pidFromHelperOutput(string(stdout)); pid != 0 {
		e.grandchildren = append(e.grandchildren, pid)
	}
	return "the tool ran", 1, nil
}

// THE WRITER. The reap path was once correct and never reached, because nothing on the tool side
// published a process to it. This test spawns through the production runner (core.OSProcessRunner,
// behind scoped_cli and the skills script path), so it goes RED the moment that site stops calling
// proc.RunInTurn and goes back to cmd.Run: the grandchild its child left behind then belongs to
// nobody. The turn's own group is not what saves it -- RunInTurn reaps a command's group as soon as
// it has waited on it -- so the turn-context binding is pinned separately, by
// TestRun_ReapsASubprocessStillRunningWhenTheTurnEnds.
func TestRun_ReapsAGrandchildATooLeftBehind(t *testing.T) {
	if runtime.GOOS == "windows" {
		// proc.InGroup is a no-op on Windows and proc.KillGroup kills only the direct child
		// (internal/proc/group.go), so a grandchild whose parent has exited is not reaped there.
		t.Skip("Windows does not reap a grandchild after its parent exits; see proc.InGroup")
	}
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
	if len(ex.grandchildren) == 0 {
		t.Fatal("setup: the tool subprocess did not report a grandchild pid, so the test proves nothing")
	}

	for _, pid := range ex.grandchildren {
		requireDead(t, pid, "the turn")
	}
}

// lingeringExecutor stands for the other tool shape: it starts a real subprocess through the
// production runner on the TURN's context and returns while that subprocess is still running. The
// pid file is how the still-running child reports itself, since the runner's stdout only arrives
// when the command is over and this one never is.
type lingeringExecutor struct {
	pidFile string
	pid     int
}

func (e *lingeringExecutor) RunLoop(ctx context.Context, _ *Session) (string, int, error) {
	go func() {
		_, _, _ = core.OSProcessRunner{}.Run(ctx, os.Args[0],
			[]string{"-test.run=^TestLingeringHelper$"}, "",
			append(os.Environ(), lingerPIDFileEnv+"="+e.pidFile))
	}()
	e.pid = pidFromFile(e.pidFile)
	return "the tool left a subprocess running", 1, nil
}

// THE TURN-CONTEXT BINDING. RunInTurn reaps every command it has waited on, so a tool that RETURNS
// while its subprocess is still running is the only work the turn's own group has left -- and
// therefore the only thing that can fail when Run stops binding that group to the turn's context
// (the proc.WithTurnGroup line in pipeline_run.go). Without the binding the subprocess joins no set,
// finalizeTurn reaps nothing, and it outlives the turn that started it.
//
// It is not racy in either direction: the tool's process is either in the set when Reap runs and is
// killed there, or it arrives after and TurnGroup.Add kills it on the spot. Both routes exist only
// because a group was bound.
func TestRun_ReapsASubprocessStillRunningWhenTheTurnEnds(t *testing.T) {
	store := testutil.TempStore(t)
	ex := &lingeringExecutor{pidFile: filepath.Join(t.TempDir(), "linger.pid")}
	p := New(PipelineDeps{Store: store, Executor: ex})

	if _, err := p.Run(context.Background(), PresetAPI(), Input{
		Content: "what is the capital of France and why does it matter",
		AgentID: "test",
	}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if ex.pid == 0 {
		t.Skip("cannot run a helper process on this host: the tool's subprocess never reported its pid")
	}
	// A FAILING run is the run that leaves it alive, so this is the cleanup that matters.
	t.Cleanup(func() {
		if proc, err := os.FindProcess(ex.pid); err == nil {
			_ = proc.Kill()
		}
	})

	requireDead(t, ex.pid, "the turn")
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

// pidFromFile polls until the helper has reported its pid, or the deadline passes. 0 means it never
// did, which the caller reads as "this host cannot run the helper" rather than as a reaped process.
// Polling rather than sleeping is what this repo's tests require.
func pidFromFile(path string) int {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil {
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
