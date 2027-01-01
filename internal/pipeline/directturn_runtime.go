package pipeline

import (
	"context"

	"roboticus/internal/pipeline/directturn"
)

// directRuntime builds the value seam the direct stages read. It is built per call, so a stage
// always sees the current pipeline state.
func (p *Pipeline) directRuntime() directturn.Runtime {
	roots := p.currentRoots()
	return directturn.Runtime{Store: p.store, Workspace: roots.Workspace, CurrentRoot: roots.CurrentRoot}
}

// directTurn copies the turn fields the direct stages use. Session, Trace and Diag stay
// pointers, so the stage writes to the recorders of this turn.
func (pc *pipelineContext) directTurn() directturn.Turn {
	return directturn.Turn{
		Content:       pc.content,
		StoredContent: pc.storedContent,
		TurnID:        pc.turnID,
		Session:       pc.session,
		Trace:         pc.tr,
		Diag:          pc.dr,
	}
}

// viaDirectTurn adapts a directturn stage to the dispatch table. An error or a nil reply
// returns without completing the turn, as the stages did before the move. A reply completes the
// turn through completeDirectTurn, which stays the only place that runs the completion sequence.
func viaDirectTurn(stage func(directturn.Runtime, context.Context, directturn.Turn) (*directturn.Reply, error)) func(*Pipeline, context.Context, *pipelineContext) (*Outcome, error) {
	return func(p *Pipeline, ctx context.Context, pc *pipelineContext) (*Outcome, error) {
		r, err := stage(p.directRuntime(), ctx, pc.directTurn())
		if err != nil || r == nil {
			return nil, err
		}
		return p.completeDirectTurn(ctx, pc, r.Content, r.Model)
	}
}
