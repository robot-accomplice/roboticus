package pipeline

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/proc"
)

// pipelineContext carries mutable state threaded through pipeline stages.
// This replaces the ~20 local variables that were scattered across Run().
type pipelineContext struct {
	// Immutable inputs.
	cfg   Config
	input Input
	start time.Time

	// Trace recorder — spans are opened and closed by each stage.
	tr *trace.TraceRecorder
	dr *turndiag.TurnDiagnosticsRecorder

	// rateLimits accumulates the worst provider rate-limit observation across every
	// provider call this turn makes, so a cloud failure can be attributed to throttling
	// rather than guessed at (KOP-191 (#439)).
	rateLimits *llm.RateLimitCollector

	// State accumulated across stages.
	session          *Session
	content          string // execution content; may be expanded for short-followup context
	storedContent    string // operator-authored transcript content after safety sanitization
	msgID            string
	turnID           string
	taskID           string
	dedupFP          string // dedup fingerprint — Release is deferred in Run()
	isBotCommand     bool
	threatCaution    bool
	correctionTurn   bool
	toolGrounded     bool // embedder verdict: the answer needs current or external state
	decomp           *DecompositionResult
	synthesis        tasksynth.TaskSynthesis
	policy           turnpolicy.TurnEnvelopePolicy
	memoryBlock      string
	delegationResult string
	secClaim         core.SecurityClaim

	// procGroup collects the process groups this turn's tools spawned. finalizeTurn reaps all of
	// them. It holds a SET rather than one handle because a turn runs several tools: with one handle
	// the second tool to spawn evicts the first, and that first tree becomes unreapable - the same
	// orphaning the reap exists to prevent, one level up. Run binds it to the turn's context, which
	// is how a tool reaches it (see proc.RunInTurn).
	procGroup *proc.TurnGroup

	// cancelRun is the CancelFunc of the turn's own cancelable context. Run stores it here so the
	// registration after stage 6 can hand it to the TurnCanceller keyed by the turn id, and so
	// finalizeTurn can clear that registry entry on the way out.
	cancelRun context.CancelFunc

	// cancelToken is the ownership token the TurnCanceller returns when this turn registers its
	// cancel. finalizeTurn passes it back to Clear so the turn removes only the entry it owns: a
	// colliding, caller-suppliable turn id that failed to take the slot holds token 0 and clears
	// nothing.
	cancelToken uint64

	// finalized guards against a double close: Run defers finalizeTurn, and an early return that
	// already finalized must not write a second record.
	finalized bool

	// traceStored records that this turn's pipeline_traces row has already been written. See
	// storeTurnTrace: the table has no uniqueness on turn_id, so a second write is a duplicate row.
	traceStored bool

	// taskEnded records that this turn's task has already reached its terminal state. A success
	// stage moves the task itself and Run also defers finalizeTurn, which would otherwise complete
	// it a SECOND time - bumping CompletedAt past the real completion and redoing the terminal work
	// on every successful turn. This is the once-only guard endTurnTask reads, the sibling of
	// traceStored and the diagnostics recorder's dirty flag, so the turn ends in exactly one place.
	taskEnded bool

	// slowPathInformed records that the proactive user-facing "still working"
	// notice has already fired for this turn. Written and read only by the
	// watchdog goroutine (slowPathInform) so a long stage producing repeated
	// liveness probes delivers exactly ONE inform — never spam.
	slowPathInformed bool

	// humanWait marks the spans of this turn that are blocked on the OPERATOR rather than on the
	// framework. Written by whatever waits on a person (today: the ReAct loop's approval gate, via
	// the context), read by the stage watchdog so an approval wait is not reported as a stall.
	humanWait *core.HumanWait
}

// operatorText is what the operator wrote this turn. Short-followup expansion
// rewrites content into a harness instruction for the model; anything that
// derives the operator's goals (transcript, verification subgoals) must read
// the operator's words, not the harness wrapper (turn 3c7099a5).
func (pc *pipelineContext) operatorText() string {
	if strings.TrimSpace(pc.storedContent) == "" {
		return pc.content
	}
	return pc.storedContent
}
