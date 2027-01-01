//go:build windows

package updatecmd

import (
	"errors"
	"io/fs"
	"syscall"
)

// Windows error numbers for a file held open by another process. These are the
// transient, retryable locks a running Roboticus daemon (or its embedder/voice
// sidecar) imposes on the binaries an upgrade tries to replace — Windows, unlike
// Unix, cannot overwrite or delete a file that is currently open.
const (
	errorAccessDenied     = syscall.Errno(5)  // ERROR_ACCESS_DENIED
	errorSharingViolation = syscall.Errno(32) // ERROR_SHARING_VIOLATION ("used by another process")
	errorLockViolation    = syscall.Errno(33) // ERROR_LOCK_VIOLATION
)

// isFileInUseErr reports whether err is a transient Windows file-lock (the target is
// held open by another process) rather than a genuinely broken artifact. Retryable
// after stopping Roboticus.
func isFileInUseErr(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case errorSharingViolation, errorLockViolation, errorAccessDenied:
			return true
		}
	}
	return errors.Is(err, fs.ErrPermission)
}
