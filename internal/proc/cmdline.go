// cmdline.go — reading what a live process was actually started to do.
//
// IsAlive answers "is a process with this PID running", which is not the same question as "is MY
// process still running". PIDs are reused, so a live PID recorded hours ago is evidence of nothing
// on its own. The corroborating fact is the command line: a process whose command line names the
// resource we recorded is ours, and one that does not is a stranger wearing a recycled number.
//
// Both functions here distinguish "no" from "cannot tell", because every caller in this codebase
// acts destructively on the answer — terminating a process, deleting a profile directory. A scan
// that silently reports absence when it simply could not see is the shape that makes those actions
// unsafe, so the incompleteness is returned rather than folded into the result.
package proc

import (
	"os"
	"strings"

	"github.com/shirou/gopsutil/v4/process"
)

// CommandLine returns the full command line of a live process. ok=false means the command line
// could not be read — the process exited between calls, or it belongs to another user — and is
// never to be read as "the command line is empty".
func CommandLine(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return "", false
	}
	cmd, err := p.Cmdline()
	if err != nil || strings.TrimSpace(cmd) == "" {
		return "", false
	}
	return cmd, true
}

// AnyCommandLineMatches reports whether any live process's command line satisfies match.
//
// The predicate is supplied by the caller rather than a substring being taken here, because
// deciding whether a command line names a given resource is domain knowledge — a path can be
// spelled several ways for the same directory — and that judgement belongs with the domain that
// recorded the resource, not with process enumeration.
//
// complete reports whether the scan actually saw every process. It is false when the process list
// could not be obtained at all, and when any individual command line could not be read — an
// unreadable process is exactly the one that might have been the match. So `found=false,
// complete=false` means UNKNOWN, not absent, and a caller about to destroy something must treat it
// that way. `found=false, complete=true` is the only result that proves absence.
func AnyCommandLineMatches(match func(cmdline string) bool) (found, complete bool) {
	if match == nil {
		return false, false
	}
	all, err := process.Processes()
	if err != nil || len(all) == 0 {
		return false, false
	}
	self := uint32(os.Getuid())
	complete = true
	for _, p := range all {
		cmd, err := p.Cmdline()
		if err == nil {
			if match(cmd) {
				return true, true
			}
			continue
		}
		// Cannot read this one's command line. Whether that is a real gap in the evidence depends
		// on whether it could have been a match at all, and there are two ways it could not.
		//
		// It EXITED between enumeration and this read. A process that is no longer running cannot
		// be holding anything, so its opacity costs the scan nothing. Without this the result is
		// nondeterministic on a busy host -- any unrelated short-lived process ending mid-scan
		// turns a provable absence into an unknown -- and a check whose answer depends on what else
		// the machine happened to be doing is not a check.
		if !IsAlive(int(p.Pid)) {
			continue
		}
		// It belongs to ANOTHER USER, so it cannot be one this process launched. Without this the
		// scan is permanently inconclusive on any multi-user host: macOS answers Cmdline with a
		// permission error for every root-owned daemon, and a scan that can never prove absence has
		// silently disabled whatever it gates.
		if uids, uerr := p.Uids(); uerr == nil && !containsUID(uids, self) {
			continue
		}
		// Ours, or unattributable. Either way it might have been the match, so absence is no
		// longer provable. Keep scanning: a positive match elsewhere is still a stronger answer.
		complete = false
	}
	return false, complete
}

func containsUID(uids []uint32, want uint32) bool {
	for _, u := range uids {
		if u == want {
			return true
		}
	}
	return false
}
