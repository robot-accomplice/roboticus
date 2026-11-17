// Code organization: the third-party-text classification (KOP-311), split from semantics.go to
// keep that file under the 500-line cap. It reads the operation-class map defined there.
package tools

import "strings"

// thirdPartyInspectionTools are the Inspection tools whose output a third party
// wrote (mail From, Subject, Body). The other Inspection tools report framework
// state. Add a mail read tool here when you classify it as Inspection.
var thirdPartyInspectionTools = map[string]bool{
	"read_inbox":  true,
	"read_mail":   true,
	"search_mail": true,
}

// ReturnsThirdPartyText reports whether a tool's output can carry text that a
// party other than the operator or the framework wrote: mail, calendar events,
// web pages, files, command output, MCP results. The loop marks that output as
// untrusted data before the model reads it.
//
// Fail-closed by construction: a tool is exempt only when its class reports
// framework-internal state or the result of the agent's own write. Every other
// class, OperationUnknown included, is marked. So a new connector (an MCP server,
// a calendar read tool) is marked on its first call, before anyone classifies it.
//
// Every MCP result is marked, whatever its bare name. An MCP server is outside the
// framework and chooses its own tool names, so a server can call a tool
// "write_file" or "task-status". The class of that bare name does not tell who
// wrote the output.
func ReturnsThirdPartyText(name string) bool {
	lower := strings.TrimSpace(strings.ToLower(name))
	if strings.HasPrefix(lower, "mcp__") || thirdPartyInspectionTools[lower] {
		return true
	}
	switch OperationClassForName(lower) {
	case OperationInspection,
		OperationRuntimeContextRead,
		OperationCapabilityInventory,
		OperationTaskInspection,
		// Memory reads carry their own provenance disclosure (memory.Provenance);
		// a second label on top would train the reader to skip labels.
		OperationMemoryRead,
		// Delegation output is a subagent's answer. The subagent's own tool reads
		// were already marked inside its loop.
		OperationDelegation,
		OperationScheduling,
		OperationConfigWrite,
		OperationAuthorityWrite,
		OperationArtifactWrite,
		OperationDataWrite:
		return false
	default:
		return true
	}
}
