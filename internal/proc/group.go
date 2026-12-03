// group.go exposes process-group control to callers that build their own exec.Cmd.
//
// proc.Start already puts its children in a group, but the tool paths (scoped_cli, ghola,
// script_exec) construct exec.Cmd directly and cannot reach it. exec.CommandContext kills only the
// direct child on cancellation, so a shell's children, a browser's renderers, and anything else a
// tool spawned survive as orphans. Exporting the two operations lets those paths opt in without
// restructuring onto proc.Start.
package proc

import (
	"os"
	"os/exec"
)

// StartInGroup starts cmd so that KillGroup can reap it and everything it starts. It replaces
// cmd.Start: grouping and starting are one call, because on Windows the child must not run until it
// is in its group.
//
// A nil cmd is ignored: callers reach this on paths where the command may not have been built.
//
// Unix: cmd and everything it spawns join one process group, so KillGroup can reap the whole
// subtree with a single signal.
//
// Windows: the child starts suspended, joins a job object of its own, and then resumes. A process
// that the child starts later joins the same job, so KillGroup reaps the subtree by terminating the
// job. If the job cannot be made, the child still runs, a warning is logged, and KillGroup kills
// only the child.
func StartInGroup(cmd *exec.Cmd) error {
	if cmd == nil {
		return nil
	}
	return startInGroup(cmd)
}

// KillGroup kills the process, and on platforms that support it everything the process spawned.
// What is actually reaped differs by platform, so read the per-platform paragraphs below.
//
// A nil process is not an error: a turn that spawned nothing still gets reaped.
//
// Unix: kills the process's entire process group (the process plus everything it spawned),
// falling back to killing just the process if the group signal fails.
//
// Windows: a process started through StartInGroup is reaped with its job: the process and everything
// it started. Any other process is killed alone, so its grandchildren survive.
func KillGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	return killProcessGroup(p)
}
