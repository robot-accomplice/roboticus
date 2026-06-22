package agent

import agenttools "roboticus/internal/agent/tools"

// mutatingToolBlockedUnderReadOnlySurface reports whether a tool call must be
// blocked because the turn runs under a read-only tool surface (an agency
// observe/summarize/diagnose action) and the tool is not provably read-only.
// This is the execution-layer enforcement of the agency action-class policy: the
// policy gates the DECISION, this confines the tool surface so a read-only
// action cannot reach state-changing tools. It fails CLOSED: any tool not on the
// read-only allowlist is blocked — including OperationUnknown tools (e.g. an
// unclassified MCP send/create reachable via request_tools) — so an unknown
// write cannot slip through as "read-only".
func mutatingToolBlockedUnderReadOnlySurface(session *Session, toolName string) bool {
	return session != nil && session.ReadOnlyToolSurface() && !agenttools.IsReadOnlyExploration(toolName)
}
