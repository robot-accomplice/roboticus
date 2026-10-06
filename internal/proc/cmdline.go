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

// AnyCommandLineMatches reports whether any live process that could plausibly be a match has a
// command line satisfying match.
//
// Both predicates are supplied by the caller rather than decided here, because both are domain
// knowledge: which executables can hold a given resource, and whether a command line names it (a
// path has several spellings). Process enumeration should not be making either judgement.
//
// couldHold narrows the scan by EXECUTABLE NAME before any command line is read, and it is what
// makes the answer deterministic. Only processes it admits can affect the result — including its
// completeness. Scanning everything meant any unrelated process caught mid-exit made absence
// unprovable, so the verdict depended on what else the machine happened to be doing, and under load
// whatever this gates silently stopped working. A `sleep` cannot hold a browser profile and must
// not get a vote. A nil couldHold admits everything.
//
// complete reports whether the scan actually saw every candidate. It is false when the process list
// could not be obtained, and when an admitted, still-running candidate's command line could not be
// read — that one is exactly the process that might have been the match. So `found=false,
// complete=false` means UNKNOWN, not absent, and a caller about to destroy something must treat it
// that way. `found=false, complete=true` is the only result that proves absence.
func AnyCommandLineMatches(couldHold func(procName string) bool, match func(cmdline string) bool) (found, complete bool) {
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
		// Narrow by name first. Name() reads from the kernel's process table and stays readable
		// where Cmdline is refused, so this both cuts the work and keeps unrelated processes from
		// influencing completeness.
		if couldHold != nil {
			name, nerr := p.Name()
			if nerr != nil {
				// Cannot name it. The command line may still read, and it answers BOTH questions
				// the name would have: whether this could hold the thing, and whether it does. Only
				// when neither reads is there anything to be blind about.
				if cmd, cerr := p.Cmdline(); cerr == nil {
					if match(cmd) {
						return true, true
					}
					continue
				}
				// Neither readable. Absence stops being provable only if this process could be
				// holding something, and a process that is not RUNNING cannot: see holdsNothing.
				if !holdsNothing(p) && ownedBySelf(p, self) {
					complete = false
				}
				continue
			}
			if !couldHold(name) {
				continue
			}
		}
		cmd, cerr := p.Cmdline()
		if cerr == nil {
			if match(cmd) {
				return true, true
			}
			continue
		}
		// An admitted candidate whose command line will not read. If it EXITED between enumeration
		// and this read, or is a zombie awaiting reaping, it is not running and cannot be holding
		// anything, so its opacity costs the scan nothing.
		if holdsNothing(p) {
			continue
		}
		// It belongs to ANOTHER USER, so it cannot be one this process launched. Without this the
		// scan is permanently inconclusive on any multi-user host: macOS answers Cmdline with a
		// permission error for every root-owned daemon, and a scan that can never prove absence has
		// silently disabled whatever it gates.
		if !ownedBySelf(p, self) {
			continue
		}
		// Ours, admitted, alive, and opaque. It might have been the match, so absence is no longer
		// provable. Keep scanning: a positive match elsewhere is still a stronger answer.
		complete = false
	}
	return false, complete
}

// ownedBySelf reports whether the process belongs to this user. An unreadable owner counts as ours,
// because the conservative reading is the one that does not discard evidence.
// holdsNothing reports whether a process demonstrably holds no resources, so its opacity costs a
// scan nothing.
//
// Two cases qualify, and the second is the one that mattered. A process that has exited is gone.
// A ZOMBIE has also exited: it has no address space and no open files, and survives only as an
// exit status its parent has not collected. IsAlive cannot tell them apart, because kill(pid, 0)
// succeeds for a zombie, and that single fact disabled a whole subsystem: on a 774-process host,
// one defunct child was enough to make browser-profile absence permanently unprovable, so the
// mechanic's orphan reclaim silently never ran. Zombies are routine wherever a process spawns
// helpers, which is to say everywhere the daemon runs.
func holdsNothing(p *process.Process) bool {
	if !IsAlive(int(p.Pid)) {
		return true
	}
	// An unreadable status is not evidence of anything, so it stays a possible holder.
	statuses, err := p.Status()
	if err != nil {
		return false
	}
	for _, s := range statuses {
		if s == process.Zombie {
			return true
		}
	}
	return false
}

func ownedBySelf(p *process.Process, self uint32) bool {
	uids, err := p.Uids()
	if err != nil {
		return true
	}
	return containsUID(uids, self)
}

func containsUID(uids []uint32, want uint32) bool {
	for _, u := range uids {
		if u == want {
			return true
		}
	}
	return false
}
