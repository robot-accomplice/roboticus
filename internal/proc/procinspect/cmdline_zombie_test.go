//go:build !windows

package procinspect

import (
	"os/exec"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// A zombie must not make absence unprovable.
//
// THE DEFECT, measured: on a 774-process host exactly one process, a defunct child of this user,
// answered Name() with EINVAL. IsAlive said true (kill(pid, 0) succeeds for a zombie), it was
// owned by us, so the scan reported complete=false. Every caller that reads that as "I cannot
// prove absence" then refuses to act: browser.ProfileOwnerLiveness returned OwnerUnknown forever,
// the mechanic's orphan-profile reclaim requires OwnerGone, and so hundreds of megabytes of
// abandoned Chrome profiles were never reclaimed on any host that had ever left a child unreaped.
// Zombies are routine wherever a process spawns helpers.
//
// The test creates a REAL zombie (start a child, let it exit, never Wait it) rather than faking
// one, because the whole defect lives in the gap between "the PID answers kill(0)" and "the
// process is running", which only a real zombie reproduces.
func TestAnyCommandLineMatches_AZombieDoesNotBlockProvingAbsence(t *testing.T) {
	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start a helper process on this host: %v", err)
	}
	// Deliberately NOT reaped: no cmd.Wait(). The child exits immediately and stays a zombie for
	// the lifetime of this test process.
	defer func() { _ = cmd.Wait() }()
	pid := cmd.Process.Pid

	// Poll the observable condition rather than sleeping a fixed amount: how long the
	// kernel takes to leave a reaped child in Z state is host-dependent, so any fixed
	// wait is either flaky or slow. assert.Eventually is not used here because a host
	// that never produces a zombie is a SKIP, not a failure, and Eventually fails.
	isZombie := func() bool {
		p, err := process.NewProcess(int32(pid))
		if err != nil {
			return false
		}
		st, serr := p.Status()
		if serr != nil {
			return false
		}
		for _, s := range st {
			if s == process.Zombie {
				return true
			}
		}
		return false
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(5 * time.Second)
	for !isZombie() {
		select {
		case <-deadline:
			t.Skipf("child %d never became a zombie on this host; nothing to reproduce", pid)
		case <-tick.C:
		}
	}

	// Nothing on the host matches this, so a scan that can see clearly must prove absence.
	scan := AnyCommandLineMatches(
		func(string) bool { return true },
		func(cmd string) bool { return cmd == "\x00no-such-command-line\x00" },
	)
	if scan.Found {
		t.Fatal("no process carries that command line")
	}
	if !scan.Complete {
		t.Fatalf("absence was not provable with a zombie present; every caller that gates on a "+
			"conclusive answer (browser profile reclaim) is then permanently disabled; blind=%+v err=%q",
			scan.Blind, scan.Err)
	}
}
