package proc_test

import (
	"bufio"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"kopos/internal/proc"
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
	// Windows InGroup is a deliberate no-op (group_windows.go: grouping there needs a running
	// child, which does not exist before Start), so there is nothing to set. The SysProcAttr
	// contract is the Unix half of InGroup.
	if runtime.GOOS != "windows" && cmd.SysProcAttr == nil {
		t.Error("InGroup must set SysProcAttr on a real command, or KillGroup has no group to signal")
	}
}

func TestKillGroup_IsSafeOnANilProcess(t *testing.T) {
	if err := proc.KillGroup(nil); err != nil {
		t.Errorf("KillGroup(nil) = %v, want nil: a turn with no subprocess must not error on reap", err)
	}
}
