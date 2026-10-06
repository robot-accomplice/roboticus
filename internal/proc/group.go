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

// InGroup asks for cmd to be reapable as a group. What that buys differs by platform, so read the
// per-platform paragraphs below before relying on it.
//
// It must be called before Start. A nil cmd is ignored: callers reach this on paths where the
// command may not have been built.
//
// Unix: cmd and everything it spawns join one process group, so KillGroup can reap the whole
// subtree with a single signal.
//
// Windows: this is a no-op. Grouping through the Windows job object this daemon has (see
// job_windows.go) needs a running child - AssignProcessToJobObject takes a PID, and that PID does
// not exist until after Start returns, but InGroup runs before Start. So a command grouped only
// through InGroup gets no per-turn cleanup guarantee on Windows: it is not in any job, and it is
// killed alone (see KillGroup below), so any grandchildren it spawns are not reaped when the turn
// ends. Only children started through proc.Start get Windows job-object coverage, and that job's
// lifetime is the daemon's, not the turn's - it guarantees the child dies when the daemon exits, not
// when the turn that spawned it ends.
func InGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	configureProcessGroup(cmd)
}

// KillGroup kills the process, and on platforms that support it everything the process spawned.
// What is actually reaped differs by platform, so read the per-platform paragraphs below.
//
// A nil process is not an error: a turn that spawned nothing still gets reaped.
//
// Unix: kills the process's entire process group (the process plus everything it spawned),
// falling back to killing just the process if the group signal fails.
//
// Windows: kills only the process itself. There is no process-group or job-object teardown wired
// into this call, so any grandchildren the process spawned survive it.
func KillGroup(p *os.Process) error {
	if p == nil {
		return nil
	}
	return killProcessGroup(p)
}
