//go:build windows

package core

import (
	"errors"
	"syscall"
)

// errorSharingViolation is Windows ERROR_SHARING_VIOLATION (32): the file is in use by another
// process. Go's syscall package exports ERROR_ACCESS_DENIED but not this one, so it is named here
// rather than compared as a bare magic number at the call site.
const errorSharingViolation = syscall.Errno(32)

// shouldRetryRename reports whether a rename failure is the transient Windows sharing violation
// (another handle holds the destination open without FILE_SHARE_DELETE) rather than a real error.
//
// MoveFileEx surfaces this as ERROR_ACCESS_DENIED for a destination held open by a reader, and as
// ERROR_SHARING_VIOLATION when the source or destination is locked. Gated to those two errnos ONLY:
// a rename that fails for any other reason -- a bad path, a full disk, a permission problem that is
// actually about permissions -- must surface on the first attempt. Retrying those would be the mask
// this is careful not to be.
func shouldRetryRename(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errorSharingViolation)
}
