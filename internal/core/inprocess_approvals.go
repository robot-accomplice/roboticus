package core

// SpendContinuationApprovalTool is the reserved approval "tool name" for a daily inference-budget
// continuation request.
//
// Like TurnContinuationApprovalTool, nothing produces one any more: reaching the spend ceiling now
// stops the run instead of blocking the inference call on an operator decision. The constant stays
// for the same reason -- historic pending rows in the deployed databases name it.
const SpendContinuationApprovalTool = "continue_spend"

// InProcessApprovalTools are the approval sentinels that must never be resumed. They are not
// registered tools, so the durable resume sweep skips every one of them: resuming one would
// synthesize a tool call naming a tool that does not exist, against a session rebuilt without its
// tool observations. No code path creates them today; the exclusion exists for rows already on
// disk, and dropping it would start resuming exactly the records it was written to protect.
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
