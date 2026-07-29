//go:build !windows

package proc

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

	deadline := time.Now().Add(5 * time.Second)
	for {
		p, err := process.NewProcess(int32(pid))
		if err == nil {
			if st, serr := p.Status(); serr == nil {
				zombie := false
				for _, s := range st {
					if s == process.Zombie {
						zombie = true
					}
				}
				if zombie {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Skipf("child %d never became a zombie on this host; nothing to reproduce", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Nothing on the host matches this, so a scan that can see clearly must prove absence.
	found, complete := AnyCommandLineMatches(
		func(string) bool { return true },
		func(cmd string) bool { return cmd == "\x00no-such-command-line\x00" },
	)
	if found {
		t.Fatal("no process carries that command line")
	}
	if !complete {
		t.Fatal("absence was not provable with a zombie present; every caller that gates on a " +
			"conclusive answer (browser profile reclaim) is then permanently disabled")
	}
}
