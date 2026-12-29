//go:build !darwin && !linux

package security

import (
	"fmt"
	"runtime"
)

func commandConfinementSupportedOS() bool { return false }
func networkIsolationSupportedOS() bool   { return false }

// ConfineCommand has no implementation on this platform, so it refuses.
func ConfineCommand(_ string, _, _, _, _ []string) (string, []string, []string, error) {
	return "", nil, nil, fmt.Errorf("confine: %w (%s)", ErrConfinementUnsupported, runtime.GOOS)
}

// ConfineCommandNoNetwork has no implementation on this platform, so it refuses.
func ConfineCommandNoNetwork(_ string, _, _, _, _ []string) (string, []string, []string, error) {
	return "", nil, nil, fmt.Errorf("confine: %w (%s)", ErrNetworkIsolationUnsupported, runtime.GOOS)
}
