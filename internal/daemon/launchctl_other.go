//go:build !darwin

// launchctl_other.go is the non-Darwin shim for runLaunchctl. The
// macOS bootout path in control.go is gated on runtime.GOOS=="darwin"
// so this function is unreachable at runtime on Linux/Windows — it
// exists purely so control.go compiles on every platform without
// build tags of its own (which would fragment the control logic
// across multiple files for a single OS-specific code path).

package daemon

import (
	"errors"
	"runtime"
)

var runLaunchctl = func(args ...string) error {
	return errors.New("launchctl is not available on " + runtime.GOOS)
}

func macOSUserLaunchAgentPath(serviceName string) (string, error) {
	return "", errors.New("macOS LaunchAgent path is not available on " + runtime.GOOS)
}

func installMacOSUserLaunchAgent(_ *serviceConfigSnapshot, _ string) error {
	return errors.New("macOS LaunchAgent install is not available on " + runtime.GOOS)
}

func uninstallMacOSUserLaunchAgent(_ string) error {
	return errors.New("macOS LaunchAgent uninstall is not available on " + runtime.GOOS)
}

func startMacOSUserLaunchAgent(_ string) error {
	return errors.New("macOS LaunchAgent start is not available on " + runtime.GOOS)
}
