package db

import "strings"

// The tool_calls.status vocabulary, and the one question a benchmark has to ask of it.
//
// THIS IS THE SINGLE SOURCE OF TRUTH for these values, and it lives here for the same reason
// ExerciseInfraFailureClasses does: internal/db is below everything that writes or reads the
// ledger, so the writers in internal/agent and the readers in internal/modelbench can share one
// definition instead of each keeping literals that drift apart. Every one of these was previously
// a bare string at its call site.
const (
	// Recorded when the call ran and returned cleanly.
	ToolCallStatusSuccess = "success"

	// The FRAMEWORK refused the call. The model asked for something reasonable and the system
	// declined; nothing here says anything about the model's competence.
	ToolCallStatusDenied                     = "denied"                       // policy engine denial
	ToolCallStatusDeniedSandbox              = "denied_sandbox"               // confinement refused the path
	ToolCallStatusBlocked                    = "blocked"                      // dispatch-level block
	ToolCallStatusBlockedReadonly            = "blocked_readonly_action"      // mutating call on a read-only turn
	ToolCallStatusBlockedSourceReadRequired  = "blocked_source_read_required" // answer needed a source read first
	ToolCallStatusBlockedDuplicateSourceRead = "blocked_duplicate_source_read"
	ToolCallStatusOutOfSurface               = "out_of_surface" // tool not on this turn's surface
	ToolCallStatusSuppressed                 = "suppressed"
	ToolCallStatusSuppressedReplay           = "suppressed_replay"

	// The MODEL got it wrong. These are legitimate quality signal and must NOT be treated as
	// framework faults: a benchmark that excuses them stops measuring the thing it exists to
	// measure.
	ToolCallStatusInvalidArguments = "invalid_arguments"
	ToolCallStatusUnknownTool      = "unknown_tool"

	// The call ran and failed on its own terms (network, filesystem, a bug in the tool). Neither
	// a refusal nor the model's fault. This is the residual bucket, so anything that CAN be
	// classified must be classified before it lands here.
	ToolCallStatusError = "error"
)

// toolCallFrameworkFaultStatuses are the statuses that mean the framework, not the model,
// determined the outcome.
//
// Kept as a set rather than a prefix rule on purpose. "blocked_" and "suppressed_" happen to
// share prefixes today, but matching on that would silently absorb any future status someone
// names similarly -- including a model-fault one -- which is the same accident-prone matching
// this whole vocabulary exists to replace.
var toolCallFrameworkFaultStatuses = map[string]struct{}{
	ToolCallStatusDenied:                     {},
	ToolCallStatusDeniedSandbox:              {},
	ToolCallStatusBlocked:                    {},
	ToolCallStatusBlockedReadonly:            {},
	ToolCallStatusBlockedSourceReadRequired:  {},
	ToolCallStatusBlockedDuplicateSourceRead: {},
	ToolCallStatusOutOfSurface:               {},
	ToolCallStatusSuppressed:                 {},
	ToolCallStatusSuppressedReplay:           {},
}

// ToolCallStatusIsFrameworkFault reports whether this ledger status means the FRAMEWORK decided
// the call would not proceed, as opposed to the model calling a tool badly or the tool failing.
//
// This is the predicate a benchmark needs before it can attribute a low score. Scoring a
// framework refusal as model quality is not hypothetical: a Qwen2.5-Coder-7B CODING baseline fell
// from 0.76 to 0.21 on 2026-08-04 because a refused write_file was indistinguishable from a model
// that wrote nothing, and the collapsed figure replaced the last good baseline.
//
// It answers from the recorded status alone and never inspects the output text. Recovering this
// from prose is the defect the typed vocabulary above replaced.
func ToolCallStatusIsFrameworkFault(status string) bool {
	_, ok := toolCallFrameworkFaultStatuses[strings.ToLower(strings.TrimSpace(status))]
	return ok
}
