// Package ledgervocab holds the recorded-outcome vocabulary that writers and readers of the
// ledger share: the tool_calls.status values and the exercise result classes that are not model
// quality evidence.
//
// It is a leaf package. It imports only the standard library, so internal/db, internal/llm,
// internal/agent and the benchmark readers can all depend on it without an edge between them
// (KOP-453: internal/llm must not import internal/db).
package ledgervocab

import "strings"

// The tool_calls.status vocabulary, and the one question a benchmark has to ask of it.
//
// THIS IS THE SINGLE SOURCE OF TRUTH for these values. This leaf package is below everything that
// writes or reads the ledger, so the writers in internal/agent and the readers in internal/llm and
// internal/modelbench share one definition instead of each keeping literals that drift apart. Every one of these was previously a bare string at
// its call site.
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
	ToolCallStatusOutOfSurface               = "out_of_surface"              // tool not on this turn's surface
	ToolCallStatusBlockedSubagentToolScope   = "blocked_subagent_tool_scope" // tool outside the subagent's allow-list (or scope unresolvable)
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

// toolCallDenialStatuses are the statuses where the framework REFUSED the call: authority,
// confinement, or the tool not being available on this turn. The call never ran.
//
// Kept as a set rather than a prefix rule on purpose. "blocked_" and "suppressed_" happen to
// share prefixes today, but matching on that would silently absorb any future status someone
// names similarly -- including a model-fault one -- which is the same accident-prone matching
// this whole vocabulary exists to replace.
var toolCallDenialStatuses = map[string]struct{}{
	ToolCallStatusDenied:                     {},
	ToolCallStatusDeniedSandbox:              {},
	ToolCallStatusBlocked:                    {},
	ToolCallStatusBlockedReadonly:            {},
	ToolCallStatusBlockedSourceReadRequired:  {},
	ToolCallStatusBlockedDuplicateSourceRead: {},
	ToolCallStatusOutOfSurface:               {},
	ToolCallStatusBlockedSubagentToolScope:   {},
}

// toolCallSuppressionStatuses are the statuses where the framework dropped a call it judged
// redundant -- a replayed identical call, a duplicate. Distinct from a denial: nothing refused
// the model's authority, the work was simply already done.
var toolCallSuppressionStatuses = map[string]struct{}{
	ToolCallStatusSuppressed:       {},
	ToolCallStatusSuppressedReplay: {},
}

// ToolCallStatusIsDenial reports whether the framework REFUSED this call.
//
// This is the predicate the guard chain needs. It replaces a marker list that matched tool output
// for "absolute paths must be in allowed_paths list", "not in allowed paths", "requires operator
// authority" and friends -- reconstructing, by grepping English, a fact the policy engine and the
// sandbox had both already established. Reword any of those messages and the match silently
// stopped working; that is the coupling this removes.
func ToolCallStatusIsDenial(status string) bool {
	_, ok := toolCallDenialStatuses[normalizeToolCallStatus(status)]
	return ok
}

func normalizeToolCallStatus(status string) string {
	return strings.ToLower(strings.TrimSpace(status))
}

// ToolCallStatusIsFrameworkFault reports whether this ledger status means the FRAMEWORK refused
// the call (policy denial, sandbox confinement, out-of-surface, readonly/source-read block), as
// opposed to the model calling a tool badly, the tool failing, or the loop's anti-churn/replay
// guard suppressing a redundant model call (GitHub #404).
//
// This is the predicate a benchmark needs before it can attribute a low score. Scoring a
// framework refusal as model quality is not hypothetical: a Qwen2.5-Coder-7B CODING baseline fell
// from 0.76 to 0.21 on 2026-08-04 because a refused write_file was indistinguishable from a model
// that wrote nothing, and the collapsed figure replaced the last good baseline. Conversely, a
// model repeating search_files 15 times until the churn guard suppresses the duplicates is model
// behavior, not a framework fault.
//
// It answers from the recorded status alone and never inspects the output text. Recovering this
// from prose is the defect the typed vocabulary above replaced.
func ToolCallStatusIsFrameworkFault(status string) bool {
	_, ok := toolCallDenialStatuses[normalizeToolCallStatus(status)]
	return ok
}
