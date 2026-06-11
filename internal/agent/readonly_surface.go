package agent

import agenttools "roboticus/internal/agent/tools"

// mutatingToolBlockedUnderReadOnlySurface reports whether a tool call must be
// blocked because the turn runs under a read-only tool surface (an agency
// observe/summarize/diagnose action) and the tool makes execution progress
// (artifact/authority/data writes, scheduling, execution, delegation). This is
// the execution-layer enforcement of the agency action-class policy: the policy
// gates the DECISION, this confines the tool surface so a read-only action
// cannot reach state-changing tools.
func mutatingToolBlockedUnderReadOnlySurface(session *Session, toolName string) bool {
	return session != nil && session.ReadOnlyToolSurface() && agenttools.MakesExecutionProgress(toolName)
}
