//go:build linux

package security

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// execEnvChannel returns a descriptor that survives exec and reads back payload from its start.
// A memfd lives only in memory, has no path another process could open, and has no size limit,
// so an environment of any size is hidden. A pipe held only 64 KiB, and a larger environment
// stayed visible.
func execEnvChannel(payload []byte) (int, error) {
	fd, err := unix.MemfdCreate("roboticus-exec-env", 0) // no MFD_CLOEXEC: the new image reads it
	if err != nil {
		return -1, fmt.Errorf("memfd: %w", err)
	}
	n, err := unix.Write(fd, payload)
	if err == nil && n != len(payload) {
		err = fmt.Errorf("environment is %d bytes, the memfd took %d", len(payload), n)
	}
	if err == nil {
		_, err = unix.Seek(fd, 0, 0)
	}
	if err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}
