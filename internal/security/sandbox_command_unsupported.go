//go:build !darwin && !linux

package security

import (
	"fmt"
	"runtime"
)

// ConfineCommand has no implementation on this platform, so it refuses. The operator can choose to
// run bash unconfined with sandbox.confine_bash = false; the code does not choose it for them.
func ConfineCommand(_ string, _, _, _, _ []string) (string, []string, []string, error) {
	return "", nil, nil, fmt.Errorf(
		"confine: command confinement is not supported on %s; set sandbox.confine_bash or sandbox.confine_scripts = false to run unconfined",
		runtime.GOOS)
}
