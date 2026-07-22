package core

// TurnContinuationApprovalTool is the reserved approval "tool name" for a ReAct turn-ceiling
// continuation request. A run that exhausts its turn budget mid-workflow asks the operator whether
// to continue instead of abandoning the work; that ask is carried on the ordinary approval queue so
// it reuses the existing decision, audit, and /api/approvals surfaces.
//
// It is NOT a registered tool and must never be dispatched. The decision is consumed IN PROCESS by
// the loop that is still holding the run's full ReAct history (tool observations included), which is
// precisely why this cannot go through the durable yield-resume path: a resumed turn rebuilds its
// session from persisted user/assistant/system rows only, so a continuation resumed that way would
// restart the workflow rather than continue it. The resume sweep therefore excludes rows naming this
// sentinel -- see the reconciler's approved/denied queries.
const TurnContinuationApprovalTool = "continue_run"
