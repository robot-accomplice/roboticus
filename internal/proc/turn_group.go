// turn_group.go collects the process groups one turn spawned so the turn can reap all of them.
//
// KillGroup reaps ONE group. A turn runs several tools, and every tool that spawns a subprocess
// starts a new group, so a single process handle can only ever describe the last of them: the
// earlier ones stop being referenced the moment the next tool runs. That is the same orphaning the
// group work exists to prevent, moved one level up, so the turn keeps every handle it was given.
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
	"sync"
)

// TurnGroup is the set of process groups a single turn spawned. Use NewTurnGroup; the zero value
// collects nothing that Reap will find. It is safe for concurrent use because a turn's tools are
// not guaranteed to run on one goroutine.
type TurnGroup struct {
	mu     sync.Mutex
	procs  []*os.Process
	reaped bool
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

// Reap kills every group the turn spawned. It returns how many kills landed and the first real
// failure.
//
// A process that has ALREADY FINISHED is not a failure. By the time a turn ends most of its
// subprocesses have exited normally, and their handles are kept only because a grandchild may still
// be alive in the same group; counting each of those as a failed reap would make the turn's
// interruption record claim a reap failure on nearly every turn, which is a lie about exactly the
// field that exists to report a real one.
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

// RunInTurn starts cmd in its own process group, registers it against the turn carried by ctx, and
// waits for it to finish. It is the replacement for cmd.Run at every site that runs a subprocess on
// a turn's behalf.
//
// Grouping and registering are ONE call because they are one rule. A command that is grouped but
// never registered is reapable by nobody; a command that is registered but never grouped reaps only
// its direct child. Two calls per site is two chances to write half of it.
//
// It is what covers the leak a per-command context cannot: exec's context-cancel only fires while
// the command is still running, so a tool whose child exits normally after spawning a long-lived
// process leaves that process behind with nothing watching it. The turn outlives the tool call and
// still holds the group.
//
// A ctx with no turn bound still gets the group; nothing collects it, which is the behaviour those
// callers already had.
func RunInTurn(ctx context.Context, cmd *exec.Cmd) error {
	if cmd == nil {
		return nil
	}
	InGroup(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	turnGroupFrom(ctx).Add(cmd.Process)
	return cmd.Wait()
}
