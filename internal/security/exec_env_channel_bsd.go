//go:build unix && !linux

package security

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// execEnvChannel returns a descriptor that survives exec and reads back payload. These systems
// have no memfd, so it is a Unix socket pair with both buffers sized to the payload. It lives only
// in memory and has no path another process could open. macOS accepts buffers above its ARG_MAX
// (1 MiB), and exec refuses a larger environment, so every environment that can reach this call
// fits. A pipe held only 64 KiB, and a larger environment stayed visible.
func execEnvChannel(payload []byte) (int, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return -1, fmt.Errorf("socketpair: %w", err)
	}
	r, w := fds[0], fds[1]
	err = unix.SetsockoptInt(w, unix.SOL_SOCKET, unix.SO_SNDBUF, len(payload))
	if err == nil {
		err = unix.SetsockoptInt(r, unix.SOL_SOCKET, unix.SO_RCVBUF, len(payload))
	}
	// Nothing reads until after exec. A non-blocking write fails instead of blocking forever
	// when the payload does not fit.
	if err == nil {
		err = unix.SetNonblock(w, true)
	}
	n := 0
	if err == nil {
		n, err = unix.Write(w, payload)
	}
	_ = unix.Close(w) // the reader sees EOF after the payload
	if err == nil && n != len(payload) {
		err = fmt.Errorf("environment is %d bytes, the socket took %d", len(payload), n)
	}
	if err == nil {
		_, err = unix.FcntlInt(uintptr(r), unix.F_SETFD, 0) // the read end must survive exec
	}
	if err != nil {
		_ = unix.Close(r)
		return -1, err
	}
	return r, nil
}
