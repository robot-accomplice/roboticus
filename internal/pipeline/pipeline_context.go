package pipeline

import (
	"os"
	"time"

	"roboticus/internal/core"
)

// pipelineContext carries mutable state threaded through pipeline stages.
// This replaces the ~20 local variables that were scattered across Run().
type pipelineContext struct {
	// Immutable inputs.
	cfg   Config
	input Input
	start time.Time

	// Trace recorder — spans are opened and closed by each stage.
	tr *TraceRecorder
	dr *TurnDiagnosticsRecorder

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
	decomp           *DecompositionResult
	synthesis        TaskSynthesis
	policy           TurnEnvelopePolicy
	memoryBlock      string
	delegationResult string
	secClaim         core.SecurityClaim

	// procGroup is the process handle of the turn's subprocess group, set by the first tool that
	// spawns one. finalizeTurn reaps it. Nil when the turn spawned nothing.
	procGroup *os.Process

	// finalized guards against a double close: Run defers finalizeTurn, and an early return that
	// already finalized must not write a second record.
	finalized bool

	// traceStored records that this turn's pipeline_traces row has already been written. See
	// storeTurnTrace: the table has no uniqueness on turn_id, so a second write is a duplicate row.
	traceStored bool

	// slowPathInformed records that the proactive user-facing "still working"
	// notice has already fired for this turn. Written and read only by the
	// watchdog goroutine (slowPathInform) so a long stage producing repeated
	// liveness probes delivers exactly ONE inform — never spam.
	slowPathInformed bool
}
