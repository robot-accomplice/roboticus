package daemon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// THE ASSUMPTION THIS TURNS INTO A GUARANTEE. internal/wallet serializes check-authorize-record for
// a payment behind an in-process mutex, and rests that correctness on "running more than one
// instance against a state database is already forbidden" -- which nothing enforced. A mutex is
// blind to a second process, so the concurrent-payment overspend it prevents was moved to the
// process boundary rather than removed.
//
// WritePIDFile came close and could not close it: read the PID, ask if it is alive, then write. Two
// daemons starting together can both read "no live owner" before either writes, and the thing on the
// other side of that window is a wallet that can pay twice. The kernel decides this now.
func TestInstanceLock_SecondHolderIsRefused(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "roboticus.pid")

	if err := AcquireInstanceLock(pidPath); err != nil {
		t.Fatalf("first acquisition must succeed: %v", err)
	}
	t.Cleanup(ReleaseInstanceLock)

	// A second acquisition from ANOTHER PROCESS is the case that matters: within one process the
	// call is idempotent by design, and testing that would test the guard's bookkeeping rather than
	// the lock.
	helper := exec.Command(os.Args[0], "-test.run=^TestInstanceLockHelper$")
	helper.Env = append(os.Environ(), "GO_INSTANCE_LOCK_HELPER="+pidPath)
	out, err := helper.CombinedOutput()
	if err == nil {
		t.Fatalf("a second PROCESS acquired the lock while this one holds it; the single-instance "+
			"guarantee the wallet depends on is not enforced.\n%s", out)
	}
	if !strings.Contains(string(out), "another roboticus instance is already running") {
		t.Errorf("the refusal must tell an operator what happened and what to do; got:\n%s", out)
	}
}

// The lock must be RE-acquirable once released, or a restart inside one process (and every test
// after the first) deadlocks against a guarantee that has outlived its owner.
func TestInstanceLock_ReleasedLockCanBeRetaken(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "roboticus.pid")

	if err := AcquireInstanceLock(pidPath); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	ReleaseInstanceLock()
	if err := AcquireInstanceLock(pidPath); err != nil {
		t.Fatalf("a released lock must be retakeable; got: %v", err)
	}
	ReleaseInstanceLock()
}

// Acquiring twice in ONE process is not a conflict: the guarantee is process-wide, and a daemon that
// re-entered its own startup would otherwise refuse itself.
func TestInstanceLock_SameProcessAcquisitionIsIdempotent(t *testing.T) {
	pidPath := filepath.Join(t.TempDir(), "roboticus.pid")
	if err := AcquireInstanceLock(pidPath); err != nil {
		t.Fatalf("first: %v", err)
	}
	t.Cleanup(ReleaseInstanceLock)
	if err := AcquireInstanceLock(pidPath); err != nil {
		t.Errorf("the same process must not refuse itself; got: %v", err)
	}
}

// TestInstanceLockHelper is not a real test: re-exec'd as the competing process above.
func TestInstanceLockHelper(t *testing.T) {
	pidPath := os.Getenv("GO_INSTANCE_LOCK_HELPER")
	if pidPath == "" {
		return
	}
	if err := AcquireInstanceLock(pidPath); err != nil {
		// stdout, then a non-zero exit: the parent asserts on both.
		_, _ = os.Stdout.WriteString(err.Error() + "\n")
		os.Exit(3)
	}
	_, _ = os.Stdout.WriteString("acquired\n")
}
