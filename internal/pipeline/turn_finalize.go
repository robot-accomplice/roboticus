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
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/proc"
)

// quiesceVerifyTimeout bounds how long finalizeTurn waits for a cancelled turn's tool executions to
// return before it declares the cancel an incident. It is a var, not a const, only so a test can
// shrink it to observe the incident path without a real wait; production never reassigns it.
var quiesceVerifyTimeout = 3 * time.Second

// sideEffectsUnverified is written into side_effects_committed when the tool ledger could NOT be read,
// so the row names that it could not verify rather than rendering an unknown as the empty string a turn
// that verifiably committed nothing gets. The record's contract is that what a cancel cannot undo is
// named, not hidden; on a read failure the honest statement is "unknown", not "nothing". It is a
// distinct sentinel, never a real tool name, so a reader is never misled into "no side effects" when
// the truth is "could not check" - the exact under-claim the transparency guarantee forbids.
const sideEffectsUnverified = "unverified: tool ledger unreadable"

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
		// not Cancel a cancelled context and read back a false "I stopped a live turn". Transition the
		// turns row to 'suspended' and release the session writer fence so the parked row does not stay
		// stuck in status='running' until daemon restart.
		p.clearTurnCancellation(pc)
		if p.store != nil && pc.turnID != "" {
			sessionID := ""
			if pc.session != nil {
				sessionID = pc.session.ID
			}
			p.completeTurnLifecycleWithRetry(ctx, pc.turnID, sessionID, db.TurnStatusSuspended)
		}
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
		p.endTurnTask(pc, err)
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
	// These writes are independent on purpose, not one transaction: a failed trace write must not
	// also lose the diagnostics or the interruption record (KOP-435; pinned by
	// TestFinalizeTurn_TraceWriteFailureKeepsTheOtherRecords).
	p.storeTurnTrace(ctx, pc, nil)
	p.storeTurnDiagnostics(ctx, pc.dr)

	if isInterruption(err) {
		p.recordInterruption(pc, sessionID, stage, err, reaped, reapOK)
	}
	if p.store != nil {
		status := db.TurnStatusCompleted
		if isInterruption(err) {
			status = db.TurnStatusInterrupted
		} else if err != nil {
			status = db.TurnStatusFailed
		}
		p.completeTurnLifecycleWithRetry(ctx, pc.turnID, sessionID, status)
	}
	p.endTurnTask(pc, err)
}

// completeTurnLifecycleWithRetry retries CompleteTurnLifecycle briefly on transient
// SQLite contention so a completed, failed, or suspended turn is not left stuck in 'running'.
func (p *Pipeline) completeTurnLifecycleWithRetry(ctx context.Context, turnID, sessionID, status string) {
	if p.store == nil || turnID == "" {
		return
	}
	bgCtx := context.WithoutCancel(ctx)
	var lcErr error
	for attempt := range 3 {
		lcErr = p.store.CompleteTurnLifecycle(bgCtx, turnID, sessionID, status)
		if lcErr == nil {
			return
		}
		if attempt < 2 {
			time.Sleep(time.Duration(50*(attempt+1)) * time.Millisecond)
		}
	}
	log.Warn().Err(lcErr).Str("turn", turnID).Str("status", status).Msg("failed to complete turn lifecycle after retries")
}

// clearTurnCancellation removes the turn's entry from the cancellation registry. It nil-guards both
// the registry (a hand-assembled Pipeline in a unit test has none) and the turn id (a pre-turn abort
// never registered), so it is safe on every exit path.
func (p *Pipeline) clearTurnCancellation(pc *pipelineContext) {
	if p.inflight.Canceller == nil || pc == nil || pc.turnID == "" {
		return
	}
	p.inflight.Canceller.Clear(pc.turnID, pc.cancelToken)
}

// endTurnTask moves the turn's task to its terminal state, at most once per turn.
//
// A success stage ends the task itself and Run also defers finalizeTurn, so both sides reach here on
// every successful turn. pc.taskEnded is the once-only guard that keeps the second call from bumping
// CompletedAt past the real completion and redoing the terminal transition - the sibling of the
// traceStored and diagnostics-dirty guards, so tasks.Complete/Fail/Interrupt fires exactly once.
//
// Interrupted is deliberately NOT Failed: a failure is the task's own, an interruption is something
// that happened TO it, and a forensic reader needs the two to differ. The tracker is checked because
// finalizeTurn now runs on exits a hand-assembled Pipeline can reach, and a panic in a deferred
// close would replace the turn's real outcome with a crash.
func (p *Pipeline) endTurnTask(pc *pipelineContext, err error) {
	if pc == nil || pc.taskEnded {
		return
	}
	pc.taskEnded = true
	if p.inflight.Tasks == nil {
		return
	}
	switch {
	case isInterruption(err):
		p.inflight.Tasks.Interrupt(pc.taskID, err.Error())
	case err != nil:
		p.inflight.Tasks.Fail(pc.taskID, err.Error())
	default:
		p.inflight.Tasks.Complete(pc.taskID)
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

// recordInterruption writes the forensic row, WHOLE. A write failure is logged and never propagated:
// the turn has already ended, and failing to record it must not change what the caller sees.
//
// Every column is written EXPLICITLY. reap_ok and quiesced are NOT NULL DEFAULT 1, so omitting either
// makes the row claim a success that may not have happened - a lie about exactly the failure the
// record exists to surface (Part 1's review finding). quiesced is now VERIFIED, not assumed: the
// group is reaped and then its executions are given a bounded window to return. tools_completed,
// tools_in_flight, and side_effects_committed come from the tool-work ledger, so the record names
// what the turn had done and, crucially, what a cancel could not undo.
func (p *Pipeline) recordInterruption(pc *pipelineContext, sessionID, stage string, cause error, reaped int, reapOK bool) {
	if p.store == nil {
		return
	}
	quiesced, quiesceMs := verifyTurnQuiesce(pc.procGroup, reapOK)
	completed, inFlight, sideEffects := p.readToolLedger(pc.turnID)
	persistCtx, cancel := p.persistenceContext()
	defer cancel()
	channelName, recipient, inputSnippet := interruptedTurnRecoveryFields(pc)
	if _, execErr := p.store.ExecContext(persistCtx,
		`INSERT INTO turn_interruptions
		   (id, turn_id, session_id, reason, stage, elapsed_ms,
		    tools_completed, tools_in_flight, side_effects_committed,
		    processes_reaped, reap_ok, quiesced, quiesce_ms,
		    channel, reply_recipient, input_content)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), pc.turnID, sessionID, cause.Error(), stage,
		time.Since(pc.start).Milliseconds(),
		completed, inFlight, sideEffects,
		reaped, turndiag.BoolToInt(reapOK), turndiag.BoolToInt(quiesced), quiesceMs,
		channelName, recipient, inputSnippet,
	); execErr != nil {
		log.Warn().Err(execErr).Str("turn", pc.turnID).
			Msg("pipeline: could not record the turn interruption")
	}
}

func interruptedTurnRecoveryFields(pc *pipelineContext) (channelName, recipient, inputSnippet string) {
	if pc == nil || pc.input.Autonomous {
		return "", "", ""
	}
	channelName = strings.TrimSpace(pc.input.Platform)
	recipient = strings.TrimSpace(pc.input.ChatID)
	if recipient == "" {
		recipient = strings.TrimSpace(pc.input.SenderID)
	}
	inputSnippet = strings.TrimSpace(pc.input.Content)
	if runes := []rune(inputSnippet); len(runes) > 500 {
		inputSnippet = string(runes[:500])
	}
	return channelName, recipient, inputSnippet
}

// verifyTurnQuiesce confirms a cancelled turn actually settled: the process group reaped cleanly AND
// its tool executions returned within the deadline. A failed reap is never quiesced whatever the
// executions did - a surviving subprocess is exactly the un-settled state the column exists to flag.
// It returns the verdict and how long the wait took, which is quiesce_ms.
func verifyTurnQuiesce(group *proc.TurnGroup, reapOK bool) (bool, int64) {
	drained, elapsed := group.WaitQuiesced(quiesceVerifyTimeout)
	return reapOK && drained, elapsed.Milliseconds()
}

// readToolLedger reconstructs, from the durable tool_calls record for the turn, what an interrupted
// turn had done. A read failure degrades to zero counts and names the un-verifiability in
// side_effects_committed (sideEffectsUnverified) rather than an empty string; the record is still
// worth writing, and the marker keeps it from claiming a clean turn it could not confirm.
//
// A tool is COMPLETED when its recorded outcome is settled (success, or a reported failure - it
// finished either way). It is IN FLIGHT when the outcome is unsettled: an actuation delivered but not
// confirmed, or a partial, is work that was still underway when the turn was taken away. A cancel
// cannot undo what a side-effecting tool already committed, so any completed-or-unsettled tool that
// REQUIRES replay protection (a bash run, a file write, an email send) is named in the un-doable set;
// a read commits nothing and a reported failure did not land, so neither is named.
func (p *Pipeline) readToolLedger(turnID string) (completed, inFlight int, sideEffects string) {
	if p.store == nil || turnID == "" {
		return 0, 0, ""
	}
	persistCtx, cancel := p.persistenceContext()
	defer cancel()
	rows, err := db.NewToolsRepository(p.store).ListByTurn(persistCtx, turnID)
	if err != nil {
		log.Warn().Err(err).Str("turn", turnID).
			Msg("pipeline: could not read the tool ledger for the interruption record")
		// The counts are unknown, but side_effects_committed must not read as a clean turn's empty
		// string: name the failure to verify so a reader is never told "nothing" when the truth is
		// "could not check". A side-effecting tool may already have committed.
		return 0, 0, sideEffectsUnverified
	}
	committed := map[string]struct{}{}
	for _, r := range rows {
		if ledgerStatusInFlight(r.Status) {
			inFlight++
		} else {
			completed++
		}
		if ledgerStatusCommitted(r.Status) && agenttools.RequiresReplayProtection(r.ToolName) {
			committed[r.ToolName] = struct{}{}
		}
	}
	return completed, inFlight, joinSorted(committed)
}

// ledgerStatusInFlight reports whether a recorded tool status means the tool's effect was still
// unsettled at interruption. Only delivered-but-unconfirmed and partial actuations qualify; a plain
// success or a reported failure both finished.
func ledgerStatusInFlight(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "unconfirmed", "partial":
		return true
	default:
		return false
	}
}

// ledgerStatusCommitted reports whether a recorded tool status means the tool's side effect may have
// landed and therefore cannot be undone. A reported failure did not commit; everything else (success,
// or an unsettled delivery that may have taken effect) is treated as possibly-committed, because the
// record must not under-claim an un-doable action.
func ledgerStatusCommitted(status string) bool {
	return strings.ToLower(strings.TrimSpace(status)) != "failed"
}

// joinSorted renders a set of tool names as a stable, comma-separated list so the recorded
// side-effect string does not vary with map iteration order.
func joinSorted(set map[string]struct{}) string {
	if len(set) == 0 {
		return ""
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
