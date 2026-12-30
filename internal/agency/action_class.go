package agency

import "strings"

const (
	ActionClassObserve      = "observe"
	ActionClassSummarize    = "summarize"
	ActionClassDiagnose     = "diagnose"
	ActionClassPrepareBrief = "prepare_brief"
)

// IsReadOnlyActionClass reports whether an agency action class must be confined
// to read-only tools at execution. observe/summarize/diagnose are the executing
// classes (the configured AllowedActionClasses) and all three are read-only
// intents: they inspect, summarize, or diagnose state and must never mutate it.
// Any other class (e.g. queue_scheduler_job) is not read-only and is gated
// separately by AllowedActionClasses policy.
//
// This exists because the action-class policy gates the DECISION but not the
// execution tool surface: recorded 2026-06-09, a 'summarize' approval on a stale
// task called orchestrate-subagents and retry-task, spawning three self-funding
// workflows. Execution under a read-only class must not reach mutating tools.
func IsReadOnlyActionClass(class string) bool {
	switch strings.ToLower(strings.TrimSpace(class)) {
	case ActionClassObserve, ActionClassSummarize, ActionClassDiagnose, ActionClassPrepareBrief:
		return true
	default:
		return false
	}
}

// HasExecutor reports whether an action class has a real, targeted executor
// today. Only the read-only analysis classes do: they run as a read-only-
// confined pipeline turn (see IsReadOnlyActionClass + agencyexec.PipelineExecutor
// ReadOnlyToolSurface). queue_scheduler_job has NO targeted queue executor, so an
// execute_allowed disposition would fall through to a full-tool-surface model
// turn with write intent and no confinement — exactly the unbounded path D4
// closes. An executor-less class must never reach execute_allowed; the policy
// degrades it to propose_only so it still surfaces for the operator.
func HasExecutor(class string) bool {
	return IsReadOnlyActionClass(class)
}
