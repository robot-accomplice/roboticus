//go:build !windows

package updatecmd

import (
	"errors"
	"syscall"
)

// isFileInUseErr reports the Unix analog of a transient in-use lock: ETXTBSY ("text
// file busy"), returned when replacing a currently-running executable. It is the
// retryable-after-stop class, distinct from a permission error (EACCES) or a corrupt
// artifact, which stay fail-loud. On Unix a plain open file can normally be replaced,
// so this is rare — but classifying it keeps the runtime-provisioning contract
// symmetric across platforms.
func isFileInUseErr(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == syscall.ETXTBSY
	}
	return false
}
