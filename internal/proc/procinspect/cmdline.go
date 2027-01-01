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
package procinspect

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/shirou/gopsutil/v4/process"

	"roboticus/internal/proc"
)

// CommandLine returns the full command line of a live process. ok=false means the command line
// could not be read — the process exited between calls, or it belongs to another user — and is
// never to be read as "the command line is empty".
func CommandLine(pid int) (string, bool) {
	if pid <= 0 || pid > math.MaxInt32 {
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

// BlindProcess is a process that made a command-line scan incomplete: it could hold the resource,
// it is running, it is ours, and its command line did not read.
type BlindProcess struct {
	PID  int32
	Name string // empty when the name did not read either
	Err  string
}

// CommandLineScan is the result of AnyCommandLineMatches.
//
// Blind and Err say WHY a scan is incomplete. An incomplete scan stops a destructive caller, which
// is correct, but the caller's only symptom is that nothing happened. Without the reason, a skip
// caused by one unreadable process cannot be told apart from any other, after the fact.
type CommandLineScan struct {
	Found    bool
	Complete bool
	Blind    []BlindProcess // each process whose unreadable command line made the scan incomplete
	Err      string         // set when the process list itself could not be read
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
// Complete reports whether the scan actually saw every candidate. It is false when the process list
// could not be obtained, and when an admitted, still-running candidate's command line could not be
// read — that one is exactly the process that might have been the match. So `Found=false,
// Complete=false` means UNKNOWN, not absent, and a caller about to destroy something must treat it
// that way. `Found=false, Complete=true` is the only result that proves absence.
func AnyCommandLineMatches(couldHold func(procName string) bool, match func(cmdline string) bool) CommandLineScan {
	if match == nil {
		return CommandLineScan{Err: "no match predicate"}
	}
	all, err := process.Processes()
	if err != nil {
		return CommandLineScan{Err: "list processes: " + err.Error()}
	}
	if len(all) == 0 {
		return CommandLineScan{Err: "list processes: empty list"}
	}
	self := uint32(os.Getuid())
	var blind []BlindProcess
	for _, p := range all {
		// Narrow by name first. Name() reads from the kernel's process table and stays readable
		// where Cmdline is refused, so this both cuts the work and keeps unrelated processes from
		// influencing completeness.
		var name string
		if couldHold != nil {
			var nerr error
			name, nerr = p.Name()
			if nerr != nil {
				// Cannot name it. The command line may still read, and it answers BOTH questions
				// the name would have: whether this could hold the thing, and whether it does. Only
				// when neither reads is there anything to be blind about.
				cmd, cerr := p.Cmdline()
				if cerr == nil {
					if match(cmd) {
						return CommandLineScan{Found: true, Complete: true}
					}
					continue
				}
				// Neither readable. Absence stops being provable only if this process could be
				// holding something, and a process that is not RUNNING cannot: see holdsNothing.
				if !holdsNothing(p) && ownedBySelf(p, self) {
					blind = append(blind, BlindProcess{PID: p.Pid, Err: fmt.Sprintf("name: %v; cmdline: %v", nerr, cerr)})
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
				return CommandLineScan{Found: true, Complete: true}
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
		blind = append(blind, BlindProcess{PID: p.Pid, Name: name, Err: cerr.Error()})
	}
	return CommandLineScan{Complete: len(blind) == 0, Blind: blind}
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
	if !proc.IsAlive(int(p.Pid)) {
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
