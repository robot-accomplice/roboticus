//go:build !windows

package daemon

import (
	"os"
	"syscall"
)

// lockFileExclusive takes a non-blocking exclusive flock. Non-blocking is the point: a second
// instance must be TOLD it lost, not parked waiting for a lock the first instance holds for its
// whole life.
func lockFileExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
