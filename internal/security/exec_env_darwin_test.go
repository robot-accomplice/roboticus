//go:build darwin

package security

import "golang.org/x/sys/unix"

// kernelEnvBlock returns what any process of the same user reads from kern.procargs2 for pid:
// the exec path, argv and the exec-time environment.
func kernelEnvBlock(pid int) (string, error) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	return string(raw), err
}
