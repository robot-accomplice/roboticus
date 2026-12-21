// Code organization: the third-party-text classification (KOP-311), split from semantics.go to
// keep that file under the 500-line cap. It reads the operation-class map defined there.
package tools

import "strings"

// thirdPartyTextTools are the tools whose output a third party wrote although
// their operation class is exempt below: mail From, Subject and Body; calendar
// event title, description, location, organizer and attendee addresses. The
// other tools in those classes report framework state or the result of the
// agent's own write.
//
// The calendar writes are here because refuseIfBusy puts the clashing events
// into the refusal, so a write tool returns other people's event text on that
// path. Their class, OperationDataWrite, is exempt because a write normally
// returns only ids. This map is the override.
//
// ReturnsThirdPartyText reads this map through namedAsThirdPartyText, which is the one read
// point. A tool named here returns true. A second copy of this read would let two answers
// disagree, which is the defect the single accessor closes.
//
// Add a mail or calendar tool here when you classify it, or the OperationUnknown
// default below stops marking it and the marking is lost in silence.
//
// calendar_free_time is deliberately absent. It returns computed start and end
// timestamps only, with no text any third party wrote. A redundant label would
// train the reader to skip labels.
var thirdPartyTextTools = map[string]bool{
	toolNameReadInbox:            true,
	"read_mail":             true,
	toolNameSearchMail:           true,
	"calendar_list_events":  true,
	"calendar_read_event":   true,
	toolNameCalendarCreateEvent: true,
	"calendar_update_event": true,
	"calendar_cancel_event": true,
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
	if strings.HasPrefix(lower, "mcp__") || namedAsThirdPartyText(lower) {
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

// namedAsThirdPartyText reports whether the override names this tool. It is the single read
// point for thirdPartyTextTools. ReturnsThirdPartyText reads it to mark the result untrusted.
// The name is already lowercased and trimmed by the caller.
func namedAsThirdPartyText(lower string) bool {
	return thirdPartyTextTools[lower]
}
