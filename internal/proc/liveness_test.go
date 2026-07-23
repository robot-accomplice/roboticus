package proc

import (
	"os/exec"
	"testing"
)

// IsAlive is the load-bearing guard behind every PID-based cleanup decision in the framework: the
// mechanic proposes terminating a process, and the disk domain refuses to delete a profile, on
// this answer alone.

// WHY 0 AND NEGATIVES MATTER: a launch record written before PIDs were captured carries PID 0, and
// callers pass it straight through. Treating 0 as alive would make every legacy record look like a
// running browser and silently disable the reclaim behind it; treating it as a real PID and
// signalling it is worse still, because on Unix kill(0, sig) addresses the caller's whole process
// GROUP.
//
// This test pins the CONTRACT, and says so plainly rather than implying more: deleting the explicit
// pid<=0 guard does not make it fail, because os.Process.Signal refuses those PIDs itself on
// go1.26/darwin (measured, not assumed). The guard is defense in depth against behaviour that is
// not part of any API contract; this test is what stops the contract itself regressing.
func TestIsAlive_RejectsNonPositivePIDs(t *testing.T) {
	for _, pid := range []int{0, -1, -1000} {
		if IsAlive(pid) {
			t.Errorf("IsAlive(%d) = true; a non-positive PID names no process", pid)
		}
	}
}

func TestIsAlive_TrueForARunningProcessFalseOnceItExits(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	pid := cmd.Process.Pid
	if !IsAlive(pid) {
		t.Fatalf("IsAlive(%d) = false for a process we just started", pid)
	}
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	if IsAlive(pid) {
		t.Errorf("IsAlive(%d) = true after the process was killed and reaped", pid)
	}
}
