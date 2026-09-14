package proc

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

// THE STALE HANDLE. cmd.Wait reaps the child and RELEASES ITS PID back to the kernel. Reap's
// KillGroup is a raw kill(-pid) with no os.Process done-state left to stop it, so a handle still in
// the turn's set after Wait is a SIGKILL aimed at whatever the kernel hands that pid to next: at the
// same uid that is the operator's shell, their editor, or a concurrent build, and Reap counts the
// hit as a successful reap.
//
// This assertion has to be white-box because the defect is invisible from outside: the group is
// already dead by then, so Reap reports (0, nil) whether or not it still holds the handle, and the
// only way to see a released pid being kept armed is to look at the set.
//
// RED on deleting the `group.Remove(started)` line in RunInTurn.
func TestRunInTurn_DropsTheHandleOnceTheCommandHasBeenWaitedOn(t *testing.T) {
	g := NewTurnGroup()
	cmd := exec.Command(os.Args[0], "-test.run=^$")

	if err := RunInTurn(WithTurnGroup(context.Background(), g), cmd); err != nil {
		t.Skipf("cannot run a helper process on this host: %v", err)
	}

	g.mu.Lock()
	held := len(g.procs)
	g.mu.Unlock()
	if held != 0 {
		t.Errorf("the turn still holds %d process handle(s) for a command it has already waited on; "+
			"that pid belongs to the kernel now, and Reap would fire kill(-pid) at whoever gets it next", held)
	}
}

// The other half of the same rule: while the command is still RUNNING its handle must be in the set,
// or the turn has nothing to reap and a tool that outlives its own call leaks. Removing on Wait must
// not become removing on Start.
func TestTurnGroup_RemoveLeavesOtherHandlesAlone(t *testing.T) {
	g := NewTurnGroup()
	inFlight := &os.Process{Pid: -1}
	finished := &os.Process{Pid: -2}
	g.Add(inFlight)
	g.Add(finished)

	g.Remove(finished)

	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.procs) != 1 || g.procs[0] != inFlight {
		t.Errorf("after removing one handle the turn holds %v, want exactly the in-flight one; a "+
			"handle dropped early is a running subprocess nothing will reap", g.procs)
	}
}
