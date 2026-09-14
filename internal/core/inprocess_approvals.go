package core

// SpendContinuationApprovalTool is the reserved approval "tool name" for a daily inference-budget
// continuation request. A run that reaches the configured spend ceiling asks the operator what to
// do about THIS turn rather than silently stopping or silently spending past the limit.
//
// Like TurnContinuationApprovalTool it is NOT a registered tool and must never be dispatched: the
// decision is consumed in process by the inference call that is still blocked on it.
const SpendContinuationApprovalTool = "continue_spend"

// InProcessApprovalTools are the approval sentinels consumed IN PROCESS by a caller that is still
// running and still holding the state the decision applies to. They are never gated tool calls, so
// the durable resume sweep must skip every one of them: resuming one would synthesize a tool call
// naming a tool that does not exist, against a session rebuilt without its tool observations.
//
// This is a SET rather than a constant because the exclusion is enforced in more than one query.
// While there was exactly one sentinel each query carried its own `tool_name != ?` literal, and
// adding a second would have silently covered only whichever sites someone remembered to edit --
// the failure being invisible, since a missed exclusion does not break a build or a test, it just
// starts resuming approvals that must never be resumed. Adding a sentinel here now reaches every
// query that filters on this set.
var InProcessApprovalTools = []string{
	TurnContinuationApprovalTool,
	SpendContinuationApprovalTool,
}
