// turn_group.go collects the process groups a turn still has IN FLIGHT so the turn can reap all of
// them.
//
// KillGroup reaps ONE group. A turn runs several tools, and every tool that spawns a subprocess
// starts a new group, so a single process handle can only ever describe the last of them: the
// earlier ones stop being referenced the moment the next tool runs. That is the same orphaning the
// group work exists to prevent, moved one level up, so the turn keeps a SET rather than one handle.
//
// A handle leaves the set the moment its command is waited on, because waiting is what releases its
// pid: see RunInTurn for why holding a released pid until the end of the turn is dangerous rather
// than merely untidy.
//
// The route from a tool back to its turn is the CONTEXT. The tool layer has no pipeline type to
// carry a turn on, and the one thing every exec site already holds is the ctx it was called with -
// the same ctx the pipeline derives per turn and the same route core.WithDBWriter and
// llm.InferenceObserver already take into the layers below the pipeline. This adds no second
// mechanism to that.
package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// quiescePollInterval is how often WaitQuiesced re-checks the in-flight count while waiting for the
// turn's tool executions to return. It is a production-side wait, kept short so quiesce verification
// adds no perceptible latency to a turn that has already settled.
const quiescePollInterval = 2 * time.Millisecond

// TurnGroup is the set of process groups a single turn has running. Use NewTurnGroup; the zero value
// collects nothing that Reap will find. It is safe for concurrent use because a turn's tools are
// not guaranteed to run on one goroutine.
type TurnGroup struct {
	mu     sync.Mutex
	procs  []*os.Process
	reaped bool
	// inFlight counts the tool executions (RunInTurn calls) that have entered but not yet returned.
	// Reaping the process group kills the subprocesses; the executions themselves have not QUIESCED
	// until their goroutines have observed that and returned. WaitQuiesced reads this to tell a
	// settled turn from one still unwinding, which is the difference between a recorded interruption
	// and an incident.
	inFlight atomic.Int64
}

// NewTurnGroup returns an empty group for one turn.
func NewTurnGroup() *TurnGroup { return &TurnGroup{} }

// Add records a started process so the turn can reap its group.
//
// A nil receiver or process is ignored: a tool must never fail because nothing is collecting.
//
// A process handed over AFTER the turn already reaped is killed on the spot rather than stored.
// Storing it would leave it with no one left to reap it, which is precisely the outcome this file
// exists to make impossible; the turn it belonged to is over either way.
func (g *TurnGroup) Add(p *os.Process) {
	if g == nil || p == nil {
		return
	}
	g.mu.Lock()
	if g.reaped {
		g.mu.Unlock()
		_ = KillGroup(p)
		return
	}
	g.procs = append(g.procs, p)
	g.mu.Unlock()
}

// Registered reports how many processes are currently in the group.
//
// It exists because registration cannot otherwise be observed without a DATA RACE. exec's Start
// writes cmd.Process on the goroutine running the command, so a second goroutine polling
// cmd.Process to learn "has it started yet" races that write. A test did exactly that and CI's
// `go test -race` caught it while a plain `go test ./...` stayed green for the life of the test,
// which is why it survived: the local gate was weaker than CI.
//
// Reading the group instead is both race-free (under the same mutex Add takes) and the truer
// question. What callers actually want to know is whether RunInTurn REGISTERED the child, not
// whether exec assigned a pid; those are different instants and only the first one matters to a
// reap.
func (g *TurnGroup) Registered() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.procs)
}

// Remove drops a process whose command has already been waited on, so a later Reap cannot signal it.
//
// This is not bookkeeping tidiness. Waiting on a command reaps the child and RELEASES ITS PID back to
// the kernel, and KillGroup is a raw kill(-pid) with no os.Process done-state left to stop it. A
// handle kept in the set past that point names a pid this daemon no longer owns, and if the kernel
// has recycled it onto a new process-group leader the turn's tidy-up kills that unrelated group -
// same uid, so the operator's shell, their editor, a concurrent build - and reports it as a
// successful reap.
//
// A nil receiver or process is ignored, matching Add: a caller must never fail because nothing is
// collecting. A process that is not held is not an error either; Reap may already have taken it.
func (g *TurnGroup) Remove(p *os.Process) {
	if g == nil || p == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, held := range g.procs {
		if held == p {
			g.procs = slices.Delete(g.procs, i, i+1)
			return
		}
	}
}

// Reap kills every group the turn spawned. It returns how many kills landed and the first real
// failure.
//
// A process that has ALREADY FINISHED is not a failure. A command can exit on its own between the
// moment it was registered and the moment the turn ends, and a group with nothing left in it is
// simply nothing to kill; counting that as a failed reap would make the turn's interruption record
// claim a reap failure it did not have, which is a lie about exactly the field that exists to report
// a real one.
//
// Every group is attempted even after a failure: one process that will not die must not leave the
// rest running.
func (g *TurnGroup) Reap() (int, error) {
	if g == nil {
		return 0, nil
	}
	g.mu.Lock()
	procs := g.procs
	g.procs = nil
	g.reaped = true
	g.mu.Unlock()

	killed := 0
	var firstErr error
	for _, p := range procs {
		err := KillGroup(p)
		switch {
		case err == nil:
			killed++
		case errors.Is(err, os.ErrProcessDone):
			// Nothing left in the group. Not a reap, and not a failure either.
		case firstErr == nil:
			firstErr = err
		}
	}
	return killed, firstErr
}

// EnterInFlight records that a tool execution has begun on this turn's group. RunInTurn calls it as
// it starts a subprocess and ExitInFlight as it returns, so WaitQuiesced can tell whether every
// execution the turn started has unwound. A nil receiver is ignored, matching Add: a caller outside a
// turn (a CLI, a test) collects nothing and quiesces trivially.
func (g *TurnGroup) EnterInFlight() {
	if g == nil {
		return
	}
	g.inFlight.Add(1)
}

// ExitInFlight records that a tool execution has returned. It is the pair of EnterInFlight; RunInTurn
// defers it so it fires however the execution ends.
func (g *TurnGroup) ExitInFlight() {
	if g == nil {
		return
	}
	g.inFlight.Add(-1)
}

// WaitQuiesced reports whether the turn's tool executions have all returned, polling the in-flight
// count until it reaches zero or the deadline passes, and returns how long that took. This is the
// "loop goroutines returned" half of quiesce verification: reaping kills the processes, but an
// execution's goroutine has not necessarily observed the kill and returned yet. A nil receiver or a
// turn that started nothing quiesces immediately. A non-positive deadline checks once without
// waiting, so a caller can ask "is it settled right now?" without blocking.
func (g *TurnGroup) WaitQuiesced(deadline time.Duration) (bool, time.Duration) {
	start := time.Now()
	if g == nil {
		return true, 0
	}
	for {
		if g.inFlight.Load() == 0 {
			return true, time.Since(start)
		}
		if time.Since(start) >= deadline {
			return false, time.Since(start)
		}
		time.Sleep(quiescePollInterval)
	}
}

type turnGroupKey struct{}

// WithTurnGroup binds a turn's group set to ctx so subprocesses started anywhere under that ctx are
// reapable when the turn ends. A nil group leaves ctx alone.
func WithTurnGroup(ctx context.Context, g *TurnGroup) context.Context {
	if g == nil {
		return ctx
	}
	return context.WithValue(ctx, turnGroupKey{}, g)
}

// turnGroupFrom returns the group bound to ctx, or nil when the caller is not running under a turn
// (a CLI invocation, a test).
func turnGroupFrom(ctx context.Context) *TurnGroup {
	if ctx == nil {
		return nil
	}
	g, _ := ctx.Value(turnGroupKey{}).(*TurnGroup)
	return g
}

// RunInTurn starts cmd in its own process group, registers that group against the turn carried by
// ctx, waits for the command to finish, and then reaps and deregisters the group. It is the
// replacement for cmd.Run at every site that runs a subprocess on a turn's behalf.
//
// Grouping and registering are ONE call because they are one rule. A command that is grouped but
// never registered is reapable by nobody; a command that is registered but never grouped reaps only
// its direct child. Two calls per site is two chances to write half of it.
//
// It is what covers the leak a per-command context cannot: exec's context-cancel only fires while
// the command is still running, so a tool whose child exits normally after spawning a long-lived
// process leaves that process behind with nothing watching it.
//
// The reap happens HERE, the moment Wait returns, not at the end of the turn. Two reasons:
//
// It is complete. A grandchild cannot appear after its parent is gone, so by the time Wait returns
// everything the child left behind is already in the group. Waiting until the turn ends reaps
// exactly the same processes, later.
//
// It is the only safe moment. Wait reaps the child and RELEASES ITS PID, and KillGroup is a raw
// kill(-pid) with no os.Process done-state left to stop it. Holding the handle until the turn ends
// leaves a released pid armed for seconds or minutes, and a recycled pid whose new holder leads a
// live group means the turn's tidy-up SIGKILLs that unrelated group and calls it a successful reap.
// Reaping here narrows the window to the microseconds between Wait and the kill. In the case that
// matters - a grandchild the child left running - the group still has a live member, so the kernel
// will not recycle the leader's pid, and kill(-pid) reaches exactly that grandchild. In the empty
// case a residual remains: the pid CAN be recycled after Wait, so kill(-pid) across those
// microseconds could in principle hit a new group. That is inherent to Go reaping the leader in
// Wait, it is astronomically improbable (the pid counter would have to wrap onto this exact value in
// microseconds), and killing achieves nothing in the empty case anyway. It is not zero, only small
// - stated plainly rather than rounded away.
//
// What the turn is left holding is therefore only the commands still in flight, which is what "the
// turn reaps what is still running" should mean, and it no longer accumulates a handle per command.
//
// A ctx with no turn bound still gets the group and this reap; nothing collects it between Start and
// Wait, which is the posture those callers already had.
func RunInTurn(ctx context.Context, cmd *exec.Cmd) error {
	if cmd == nil {
		return nil
	}
	InGroup(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	group, started := turnGroupFrom(ctx), cmd.Process
	group.Add(started)
	// Mark this execution in flight so the turn's quiesce check waits for it to return, not merely
	// for the process to be killed. ExitInFlight is deferred so it fires however Wait/Remove/Kill end.
	group.EnterInFlight()
	defer group.ExitInFlight()
	err := cmd.Wait()
	// Deregister first, then kill outside the lock exactly as Reap does. In the normal flow the turn's
	// Reap runs only after every stage has returned, so it never overlaps a live RunInTurn; removing
	// the handle here is what keeps the two from both holding it once concurrency is ever introduced.
	group.Remove(started)
	_ = KillGroup(started)
	return err
}
