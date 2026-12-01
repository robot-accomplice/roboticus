//go:build linux

package security

import (
	"os"
	"strconv"
)

// kernelEnvBlock returns /proc/<pid>/environ: the exec-time environment of pid.
func kernelEnvBlock(pid int) (string, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	return string(raw), err
}
