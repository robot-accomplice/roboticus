// Package directturn holds the direct stages: deterministic stages that answer a turn from
// runtime state without inference. A stage returns a Reply when it answers the turn, or nil when
// it does not match or declines. The pipeline finishes an answered turn (trace, diagnostics,
// task, outcome guard), because the Outcome type and that sequence stay in the pipeline.
package directturn

import (
	"roboticus/internal/db"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/session"
)

// Runtime holds the pipeline state the direct stages read. The pipeline builds it on each call.
type Runtime struct {
	Store       *db.Store
	Workspace   string
	CurrentRoot string
}

// Turn is the part of the turn the direct stages read and write. Session, Trace and Diag are
// the pipeline's own pointers, so a stage writes to the same recorders as the rest of the turn.
type Turn struct {
	Content       string
	StoredContent string
	TurnID        string
	Session       *session.Session
	Trace         *trace.TraceRecorder
	Diag          *turndiag.TurnDiagnosticsRecorder
}

// Reply is the answer of a direct stage. Model is one of the ModelRuntime labels.
type Reply struct {
	Content string
	Model   string
}
