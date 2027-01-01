package admin

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"roboticus/internal/core"
)

// cfgWithPIDFile returns a config whose PID file resolves to an absolute path in a
// temp dir, so restartedDaemonStatus reads exactly the file the test controls (an
// absolute cfg.Daemon.PIDFile bypasses InstanceDir resolution) — no real daemon,
// service manager, or global state involved.
func cfgWithPIDFile(t *testing.T) (*core.Config, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "roboticus.pid")
	cfg := &core.Config{}
	cfg.Daemon.PIDFile = path
	return cfg, path
}

func writePID(t *testing.T, path string, pid int) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		t.Fatalf("write pid file: %v", err)
	}
}

// A restart reports the NEW pid: once the restarted daemon has published a live PID
// that differs from the old one, restartedDaemonStatus returns it — this is the "both
// old and new PID" contract the restart command depends on. Uses the test process's
// own PID as the guaranteed-live "new" daemon and returns on the first poll.
func TestRestartedDaemonStatus_ReportsNewLivePID(t *testing.T) {
	cfg, path := cfgWithPIDFile(t)
	newPID := os.Getpid() // definitely alive
	oldPID := newPID + 1  // any different value; the real old daemon is gone
	writePID(t, path, newPID)

	got := restartedDaemonStatus(cfg, oldPID, restartPIDReportTimeout)
	want := "running (PID " + strconv.Itoa(newPID) + ")"
	if got != want {
		t.Fatalf("restartedDaemonStatus = %q, want %q", got, want)
	}
}

// A stale/dead PID published by the restart is NOT reported as the running daemon.
// The pre-fix code returned "running (PID <deadpid>)" for any pid != oldPID; the
// liveness gate rejects a dead pid so the operator is never told a dead process is
// the new daemon. The PID is above every platform's pid_max, so it is
// deterministically non-existent (no spawning, no flake).
func TestRestartedDaemonStatus_RejectsDeadNewPID(t *testing.T) {
	cfg, path := cfgWithPIDFile(t)
	const deadPID = 2147483646 // > pid_max on Linux/macOS/Windows: cannot be alive
	writePID(t, path, deadPID)

	got := restartedDaemonStatus(cfg, 1, 50*time.Millisecond)
	if got == "running (PID "+strconv.Itoa(deadPID)+")" {
		t.Fatalf("restartedDaemonStatus reported a DEAD pid as running: %q", got)
	}
	// A dead PID file makes daemon.Status report "stopped" (stale file), so the
	// honest fallback surfaces that rather than a fabricated running-PID line.
	if got != "stopped" {
		t.Fatalf("restartedDaemonStatus = %q, want honest %q for a dead new pid", got, "stopped")
	}
}
