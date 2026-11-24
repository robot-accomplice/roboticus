package core

// TurnContinuationApprovalTool is the reserved approval "tool name" for a ReAct turn-ceiling
// continuation request.
//
// NOTHING PRODUCES ONE ANY MORE. The turn ceiling used to ask the operator whether to extend the
// run, and it blocked the turn goroutine on that ask for up to approvals.timeout_seconds -- which
// IS the whole turn budget, so the rescue could cost more wall clock than the work it rescued.
// That ask is deleted: reaching the ceiling now ends the run and finalizes the banked work.
//
// THE CONSTANT STAYS, and so does the resume-sweep exclusion that names it. Historic pending rows
// carrying this tool_name exist in the deployed databases. It is NOT a registered tool, so a sweep
// that tried to resume one would synthesize a tool call naming a tool that does not exist, against
// a session rebuilt from persisted user/assistant/system rows without its tool observations.
const TurnContinuationApprovalTool = "continue_run"
