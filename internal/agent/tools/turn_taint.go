// Code organization: the turn-taint classification (KOP-311 items 3 and 4). It reads the
// operation-class map in semantics.go and the third-party-text override in third_party_text.go.
package tools

import (
	"strings"

	"roboticus/internal/agent/memory"
)

// slackReadTools return messages, names and profiles that Slack users wrote.
var slackReadTools = map[string]bool{
	"slack_list_channels":   true,
	"slack_list_users":      true,
	"slack_read_channel":    true,
	"slack_read_thread":     true,
	"slack_search_messages": true,
}

// ownTextTools have no operation class, so the fail-closed rule would make them taint. Their output
// is not an outside author's: scoped_cli returns command output (as bash does, which by the
// 2026-12-04 decision does not taint), set_config and mechanic_repair report the framework's own
// work, and scratchpad returns what the agent parked. Two exceptions set Result.OutsideAuthor: a
// scratchpad read of an entry written in a tainted turn, and an mcp_status report that quotes a
// server's error string. They
// are listed here and not given a class in semantics.go, because other gates read that class.
var ownTextTools = map[string]bool{
	"scoped_cli":           true,
	"set_config":           true,
	"get_config":           true,
	"validate_config":      true,
	"list_sessions":        true,
	"list_recent_turns":    true,
	"get_friction_report":  true,
	"get_turn_diagnostics": true,
	"get_turn_trace":       true,
	"get_routing_status":   true,
	"get_daemon_status":    true,
	"gc_models":            true,
	"decide_proposal":      true,
	"decide_rule_proposal": true,
	"decide_grant_request": true,
	"mechanic_repair":      true,
	"list_mechanic_audit":  true,
	"mcp_status":           true,
	"mcp_test":             true,
	"scratchpad":           true,
}

// TaintsTurn reports whether a tool's output was written by an outside author: mail,
// calendar events, web pages, Slack messages, MCP results, and any tool nobody has classified.
// After such output enters a turn, the loop limits what the rest of the turn may do (KOP-311).
//
// It starts from ReturnsThirdPartyText, so it fails closed the same way: an unclassified tool
// taints on its first call. It then takes out the operator's own workspace. Workspace files,
// command output and the agent's own tables are still marked as data for the model, but they do
// not taint the turn. The workspace is not an outside author, and a taint on every file read
// would deny bash in most turns (decision of 2026-12-04).
func TaintsTurn(name string) bool {
	lower := strings.TrimSpace(strings.ToLower(name))
	if strings.HasPrefix(lower, "mcp__") || namedAsThirdPartyText(lower) || slackReadTools[lower] {
		return true
	}
	if ownTextTools[lower] || !ReturnsThirdPartyText(lower) {
		return false
	}
	switch OperationClassForName(lower) {
	case OperationArtifactRead, OperationWorkspaceInspect, OperationExecution, OperationDataRead:
		return false
	default:
		return true
	}
}

// outwardSendTools send text, an invite or a reaction that another person sees.
var outwardSendTools = map[string]bool{
	toolNameSendEmail:            true,
	"slack_post_message":    true,
	"slack_add_reaction":    true,
	toolNameChannelSend:          true,
	toolNameCalendarCreateEvent: true,
	"calendar_update_event": true,
	"calendar_cancel_event": true,
}

// outwardBrowserTools act on a web page with a value the model chose. Browser tools that run
// code or move local files (browser_evaluate, browser_run_code, browser_file_upload,
// browser_set_file_input) are NOT here. They stay on the deny path in a tainted turn, because a
// verbatim match cannot judge a script or a file path that the model rewrote.
var outwardBrowserTools = map[string]bool{
	toolNameBrowserClick:         true,
	toolNameBrowserType:          true,
	"browser_fill_form":     true,
	"browser_select_option": true,
	"browser_press_key":     true,
	"browser_hover":         true,
	"browser_drag":          true,
	"browser_drop":          true,
	toolNameBrowserCloseTab:     true,
}

// ActsOutward reports whether a tool's arguments leave the agent: a message, an invite, or an
// action on a web page. In a tainted turn such a tool asks the operator when one of its
// arguments appears in the untrusted text, and runs under the normal rules otherwise.
//
// Browser actuation is here, not on the deny path. browser_click and browser_type are
// RiskDangerous, and they always follow browser_read_page, which taints the turn. A deny would
// end every browser task at its first click.
func ActsOutward(name string) bool {
	lower := strings.TrimSpace(strings.ToLower(name))
	return outwardSendTools[lower] || outwardBrowserTools[lower]
}

// padsCarryOutsideText reports whether any returned scratchpad entry was written in a turn that
// read outside-author text. The scratchpad write adds the framework's untrusted tag to such an
// entry, and the model cannot remove it.
func padsCarryOutsideText(pads []memory.Scratchpad) bool {
	for _, p := range pads {
		if memory.UntrustedSourceFromTags(p.Tags) != "" {
			return true
		}
	}
	return false
}

// operatorReviewTools write something only the operator sees, and that reaches nobody until the
// operator acts on it. A draft waits in \Drafts; the operator reads it and sends it, or not. The
// taint gate lets these run in a tainted turn, with values from the outside text. Holding them
// as well left the operator with neither a send nor a draft (live turn 0146e578, 2026-12-07).
var operatorReviewTools = map[string]bool{
	"draft_email": true,
}

// StaysWithOperator reports whether a tool's effect stays with the operator for review.
func StaysWithOperator(name string) bool {
	return operatorReviewTools[strings.TrimSpace(strings.ToLower(name))]
}

// sometimesOutsideTools carry outside text on some calls only, and set Result.OutsideAuthor at run
// time: scratchpad and mcp_status (see ownTextTools), recall_memory and query_knowledge_graph (a
// recalled outside fact). tool_calls does not keep that mark.
var sometimesOutsideTools = map[string]bool{
	"scratchpad":            true,
	"mcp_status":            true,
	toolNameRecallMemory:         true,
	"query_knowledge_graph": true,
}

// StoredOutputMayBeOutside reports whether a stored output of the tool, read back later, must be
// taken as outside text: always for a tool that TaintsTurn, and for a tool that marks only some
// calls, because the mark of the stored call cannot be read back (fail closed).
func StoredOutputMayBeOutside(name string) bool {
	lower := strings.TrimSpace(strings.ToLower(name))
	return TaintsTurn(lower) || sometimesOutsideTools[lower]
}
