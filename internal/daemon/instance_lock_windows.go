//go:build windows

package daemon

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockFileExclusive takes an exclusive, fail-immediately lock over the whole file. Windows has no
// flock; LockFileEx with LOCKFILE_FAIL_IMMEDIATELY is the equivalent, and the lock is released when
// the handle closes, including on process death -- the same crash-safety the Unix path relies on.
func lockFileExclusive(f *os.File) error {
	ol := new(windows.Overlapped)
	return windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, ^uint32(0), ^uint32(0), ol)
}

func unlockFile(f *os.File) error {
	ol := new(windows.Overlapped)
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, ^uint32(0), ^uint32(0), ol)
}
