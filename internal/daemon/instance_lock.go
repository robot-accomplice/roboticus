// instance_lock.go — the single-instance guarantee, held by the OS rather than by a convention.
//
// WHY THIS EXISTS, and why the PID file was not already enough:
//
// internal/wallet serializes the check-authorize-record sequence for a payment behind an in-process
// mutex, and its own comment rests that correctness on "running more than one instance against a
// state database is already forbidden". Nothing enforced it. A mutex serializes goroutines inside
// one process and is blind to a second process on the same state.db, so the concurrent-payment
// overspend that lock exists to prevent was moved to the process boundary rather than removed.
//
// WritePIDFile came close: it reads the recorded PID, asks whether that process is alive, and
// refuses if it is. That is a read-then-check-then-write, and two daemons starting at the same
// moment can both read "no live owner" before either writes. The window is small and the thing on
// the other side of it is a wallet that can pay twice.
//
// An advisory file lock closes it atomically -- the kernel decides who holds it, and the loser is
// told so rather than discovering it later. The lock is held for the process lifetime and released
// by exit, which also makes a crash self-healing: no stale lock survives a kill -9, unlike a stale
// PID file, which is why the PID file stays as the human-readable record and the lock is the
// mechanism.
package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/rs/zerolog/log"
)

// instanceLock is the process-wide handle. It is a package global because the guarantee is
// process-wide: there is exactly one instance lock per process by definition, and threading a
// handle through the daemon's construction would let a second acquisition look reasonable.
var (
	instanceLockMu sync.Mutex
	instanceLockFH *os.File
)

// lockFileName sits beside the PID file rather than being the PID file itself. Locking the PID file
// directly would conflict with its atomic write-and-rename: renaming a new file over the path
// replaces the inode, and the lock is held on the inode, so the guarantee would silently detach
// from the path it is supposed to guard.
const lockFileName = "instance.lock"

// AcquireInstanceLock takes the exclusive advisory lock for this instance root, or reports who has
// it. The returned error is meant to be shown to an operator, so it names the file rather than the
// syscall.
func AcquireInstanceLock(pidFilePath string) error {
	if pidFilePath == "" {
		return fmt.Errorf("cannot lock this instance: no pid file path configured")
	}
	instanceLockMu.Lock()
	defer instanceLockMu.Unlock()
	if instanceLockFH != nil {
		return nil // already held by this process; acquiring twice is not an error
	}

	dir := filepath.Dir(pidFilePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create instance lock directory: %w", err)
	}
	path := filepath.Join(dir, lockFileName)
	fh, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open instance lock %s: %w", path, err)
	}
	if err := lockFileExclusive(fh); err != nil {
		_ = fh.Close()
		return fmt.Errorf("another roboticus instance is already running against this data directory "+
			"(%s is locked). Only one instance may run per instance root: the wallet's spend "+
			"serialization and the single-writer database assumption both depend on it. Stop the "+
			"other instance first", path)
	}
	instanceLockFH = fh
	log.Debug().Str("lock", path).Msg("instance lock acquired")
	return nil
}

// ReleaseInstanceLock drops the lock. Exiting releases it anyway -- that is the property that makes
// this crash-safe -- so this exists for an orderly shutdown and for tests that start and stop an
// instance within one process.
func ReleaseInstanceLock() {
	instanceLockMu.Lock()
	defer instanceLockMu.Unlock()
	if instanceLockFH == nil {
		return
	}
	_ = unlockFile(instanceLockFH)
	_ = instanceLockFH.Close()
	instanceLockFH = nil
}
