//go:build windows

package daemon

import "golang.org/x/sys/windows"

// stillActive is the Windows exit code (STATUS_PENDING, 259) reported by
// GetExitCodeProcess for a process that has not exited. x/sys/windows does not
// export a STILL_ACTIVE constant, so we name it here rather than use the literal.
const stillActive = 259

// processIsAlive reports whether a process with the given PID is running.
//
// Windows has no kill(pid, 0): os.FindProcess + proc.Signal(0) does not answer
// liveness there (Signal is unsupported and returns an error for every PID, so
// the Unix idiom would report every process dead). Instead open the process for
// limited-information query and read its exit code; a running process reports
// STILL_ACTIVE. OpenProcess fails for a PID that does not exist, which we treat
// as not-alive.
func processIsAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}
