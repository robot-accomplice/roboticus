package daemon

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	defaultLinuxSysctlDropInDir = "/etc/sysctl.d"
	defaultLinuxPstoreDir       = "/sys/fs/pstore"
	linuxCrashCaptureDropInFile = "99-roboticus-crash-capture.conf"
)

const linuxCrashCaptureDropInContent = `# Managed by roboticus service install (KOP-70).
# Converts kernel oops, soft lockups, and hung tasks into panics with a
# bounded reboot delay so pstore/kdump can flush crash evidence before reboot.
kernel.panic_on_oops = 1
kernel.softlockup_panic = 1
kernel.hung_task_panic = 1
kernel.panic = 10
`

// EnsureLinuxCrashCapture writes a sysctl drop-in configuring panic_on_oops,
// softlockup_panic, hung_task_panic, and a 10-second panic reboot delay so
// Linux hosts preserve crash state in pstore/kdump before rebooting (KOP-70).
// Returns changed=false when the drop-in already matches.
func EnsureLinuxCrashCapture(sysctlDir string) (bool, error) {
	target := filepath.Join(sysctlDir, linuxCrashCaptureDropInFile)
	if existing, err := os.ReadFile(target); err == nil && string(existing) == linuxCrashCaptureDropInContent {
		return false, nil
	}
	if err := os.MkdirAll(sysctlDir, 0o755); err != nil {
		return false, fmt.Errorf("create sysctl drop-in dir %s: %w", sysctlDir, err)
	}
	if err := os.WriteFile(target, []byte(linuxCrashCaptureDropInContent), 0o644); err != nil {
		return false, fmt.Errorf("write crash capture drop-in %s: %w", target, err)
	}
	return true, nil
}

// LinuxPstoreAvailable reports whether the kernel pstore directory exists on
// the host (typically /sys/fs/pstore).
func LinuxPstoreAvailable(pstoreDir string) bool {
	info, err := os.Stat(pstoreDir)
	return err == nil && info.IsDir()
}
