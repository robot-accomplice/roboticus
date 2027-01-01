package daemon

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	defaultLinuxWatchdogDevice     = "/dev/watchdog"
	defaultSystemdManagerDropInDir = "/etc/systemd/system.conf.d"
	linuxWatchdogDropInFile        = "99-roboticus-watchdog.conf"
)

const linuxWatchdogDropInContent = `# Managed by roboticus service install (KOP-69).
# Enables the Linux hardware watchdog so a kernel/platform hard-freeze
# auto-reboots instead of hanging indefinitely.
[Manager]
RuntimeWatchdogSec=30s
RebootWatchdogSec=2min
`

// EnsureLinuxHardwareWatchdog writes a systemd manager drop-in configuring
// RuntimeWatchdogSec=30s and RebootWatchdogSec=2min whenever watchdogDev
// (typically /dev/watchdog) exists on the host (KOP-69). Returns changed=false
// when the device is absent or the drop-in already matches.
func EnsureLinuxHardwareWatchdog(watchdogDev, dropInDir string) (bool, error) {
	if _, err := os.Stat(watchdogDev); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("stat watchdog device %s: %w", watchdogDev, err)
	}
	target := filepath.Join(dropInDir, linuxWatchdogDropInFile)
	if existing, err := os.ReadFile(target); err == nil && string(existing) == linuxWatchdogDropInContent {
		return false, nil
	}
	if err := os.MkdirAll(dropInDir, 0o755); err != nil {
		return false, fmt.Errorf("create systemd drop-in dir %s: %w", dropInDir, err)
	}
	if err := os.WriteFile(target, []byte(linuxWatchdogDropInContent), 0o644); err != nil {
		return false, fmt.Errorf("write watchdog drop-in %s: %w", target, err)
	}
	return true, nil
}
