// turn_finalize.go is the single place a turn ends.
//
// Run already end-brackets dedup, the session lock and the stage watchdog with defers, so those
// close on any exit. The turn's OWN closing calls did not: storeTrace, storeTurnDiagnostics and
// tasks.Complete sat on the success path, so a cancelled turn lost its trace and diagnostics at
// exactly the moment the forensic record is most wanted, left its task open, and orphaned any
// grandchild a tool had spawned.
//
// This follows the convention pipeline_run.go already states: stage methods must not defer across
// the call boundary, so Run owns the brackets.
package pipeline

import (
	"context"
	"errors"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/db"
)

// finalizeTurn drives a turn to a terminal state. It runs on EVERY exit from Run: success, error,
// and cancellation.
//
// Ordering is deliberate. The stage is read first, because storing the trace closes the in-flight
// span and the stage would then read empty. The process group is reaped next, so a subprocess cannot
// still be writing while the record is taken. Trace and diagnostics are persisted before the task is
// completed, so anything reading a completed task finds its instrumentation already present.
//
// EXCEPT for a suspended turn. agent.ErrTurnSuspended means the turn yielded at a gated tool call
// and is PARKED awaiting approval: it has not ended, so there is nothing to finalize. Finalizing it
// would fail its task, seal a terminal trace row for a turn still in flight and flush its
// diagnostics mid-turn, and the reconciler would then resume a turn whose record already says it is
// over.
//
// So a parked turn is deliberately left unfinalized, and NOTHING closes it later. The reconciler
// resumes by calling RunPipeline with a ResumeApprovalID and no TurnID, so stage 6 mints a fresh
// turn id, context and task: the parked turn's own task stays running for the process's lifetime.
// That is a deliberate leak of one in-memory tracker entry, taken over the alternative of recording
// a turn as failed while an operator is still deciding whether to approve it. The return sits above
// pc.finalized because a finalized flag on an unfinalized turn would be its own small lie, not
// because a later close is waiting to run.
func (p *Pipeline) finalizeTurn(ctx context.Context, pc *pipelineContext, err error) {
	if pc == nil || pc.finalized {
		return
	}
	if errors.Is(err, agent.ErrTurnSuspended) {
		// A parked turn's Run invocation is nonetheless over: its deferred cancelRun has fired, so the
		// registered cancel now points at a dead context. Clear it so a barge-in racing the park does
		// not Cancel a cancelled context and read back a false "I stopped a live turn". The reconciler
		// resumes under a fresh turn id, so nothing needs the old entry.
		p.clearTurnCancellation(pc)
		return
	}
	pc.finalized = true

	// Before stage 6 there is no turn: pc.turnID is unset. An abort here - validation,
	// injection defense, dedup, message storage, or a pre-turn cancellation - has no turn to
	// trace, no diagnostics keyed to a turn and nothing to record as an interruption. Writing
	// those would emit pipeline_traces and turn_interruptions rows carrying an empty turn_id and
	// session_id: rows no deleteSessionCascade can reach and that surface in the observability
	// trace list as junk, and an empty-turn_id interruption row also violates the table's
	// one-row-per-interrupted-turn intent. The task, though, is created in stage 3 (dedup),
	// before the turn in stage 6, so a post-dedup abort has a real task that must still reach its
	// terminal state; endTurnTask no-ops on an unset taskID, so a pre-dedup abort transitions
	// nothing.
	if pc.turnID == "" {
		p.endTurnTask(pc.taskID, err)
		return
	}

	// The turn has ended, so its registry entry is stale: clear it before recording, so a barge-in
	// arriving after the turn stopped is a no-op rather than a Cancel of a context already gone.
	p.clearTurnCancellation(pc)

	stage := turnStage(pc)
	reaped, reapOK := p.reapTurnProcesses(pc)

	sessionID := ""
	if pc.session != nil {
		sessionID = pc.session.ID
	}
	p.storeTurnTrace(ctx, pc, nil)
	p.storeTurnDiagnostics(ctx, pc.dr)

	if isInterruption(err) {
		p.recordInterruption(pc, sessionID, stage, err, reaped, reapOK)
	}
	p.endTurnTask(pc.taskID, err)
}

// clearTurnCancellation removes the turn's entry from the cancellation registry. It nil-guards both
// the registry (a hand-assembled Pipeline in a unit test has none) and the turn id (a pre-turn abort
// never registered), so it is safe on every exit path.
func (p *Pipeline) clearTurnCancellation(pc *pipelineContext) {
	if p.turnCanceller == nil || pc == nil || pc.turnID == "" {
		return
	}
	p.turnCanceller.Clear(pc.turnID)
}

// endTurnTask moves the turn's task to its terminal state.
//
// Interrupted is deliberately NOT Failed: a failure is the task's own, an interruption is something
// that happened TO it, and a forensic reader needs the two to differ. The tracker is checked because
// finalizeTurn now runs on exits a hand-assembled Pipeline can reach, and a panic in a deferred
// close would replace the turn's real outcome with a crash.
func (p *Pipeline) endTurnTask(taskID string, err error) {
	if p.tasks == nil {
		return
	}
	switch {
	case isInterruption(err):
		p.tasks.Interrupt(taskID, err.Error())
	case err != nil:
		p.tasks.Fail(taskID, err.Error())
	default:
		p.tasks.Complete(taskID)
	}
}

// isInterruption reports whether the turn stopped because something took it away, rather than
// because it failed. Only context cancellation and deadline expiry qualify: a tool error, a guard
// trip and a provider failure are the turn's own and must stay failures.
func isInterruption(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// turnStage names where the turn was when it ended.
//
// pc.tr is the system's existing stage tracker - every stage opens a span, and the liveness watchdog
// already reads the in-flight one to say which stage is hanging. Reading it here answers the same
// question for the interruption record, rather than adding a second bookkeeping path that a new
// stage could forget to update.
func turnStage(pc *pipelineContext) string {
	if pc.tr == nil {
		return ""
	}
	return pc.tr.CurrentSpan().Name
}

// storeTurnTrace writes this turn's pipeline_traces row, at most once.
//
// pipeline_traces has no uniqueness on turn_id and storeTraceWithArtifacts inserts with a fresh id,
// so a second call for the same turn is a DUPLICATE ROW rather than an update, and every per-turn
// trace query then has two rows to choose between. finalizeTurn now runs behind the success paths
// that already stored the trace, so the once-per-turn guarantee has to live somewhere both sides
// pass through. It lives here.
func (p *Pipeline) storeTurnTrace(ctx context.Context, pc *pipelineContext, outcome *Outcome) {
	if pc == nil || pc.traceStored {
		return
	}
	pc.traceStored = true
	sessionID := ""
	if pc.session != nil {
		sessionID = pc.session.ID
	}
	p.storeTraceWithArtifacts(ctx, pc.tr, sessionID, pc.turnID, pc.cfg.ChannelLabel, outcome)
}

// reapTurnProcesses kills the process groups the turn's tools spawned and reports what happened. A
// turn that spawned nothing reaps zero and succeeds, and so does a turn whose subprocesses all
// exited on their own - a group with nothing left in it is not a failed reap.
func (p *Pipeline) reapTurnProcesses(pc *pipelineContext) (int, bool) {
	reaped, err := pc.procGroup.Reap()
	if err != nil {
		log.Warn().Err(err).Str("turn", pc.turnID).Int("reaped", reaped).
			Msg("pipeline: could not reap the turn's process groups; subprocesses may have survived")
		return reaped, false
	}
	return reaped, true
}

// recordInterruption writes the forensic row. A write failure is logged and never propagated: the
// turn has already ended, and failing to record it must not change what the caller sees.
//
// reap_ok and quiesced are written EXPLICITLY on every row. Both columns are NOT NULL DEFAULT 1, so
// omitting either makes the row claim a success that may not have happened - a lie about exactly the
// failure the record exists to surface. quiesced is 0 because finalizeTurn takes the record
// immediately; it does not wait for in-flight work to settle, and quiesce verification belongs to
// the barge-in work that owns quiesce_ms.
func (p *Pipeline) recordInterruption(pc *pipelineContext, sessionID, stage string, cause error, reaped int, reapOK bool) {
	if p.store == nil {
		return
	}
	persistCtx, cancel := p.persistenceContext()
	defer cancel()
	if _, execErr := p.store.ExecContext(persistCtx,
		`INSERT INTO turn_interruptions
		   (id, turn_id, session_id, reason, stage, elapsed_ms, processes_reaped, reap_ok, quiesced)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
		db.NewID(), pc.turnID, sessionID, cause.Error(), stage,
		time.Since(pc.start).Milliseconds(), reaped, boolToInt(reapOK),
	); execErr != nil {
		log.Warn().Err(execErr).Str("turn", pc.turnID).
			Msg("pipeline: could not record the turn interruption")
	}
}
