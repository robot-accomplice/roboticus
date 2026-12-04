// Code organization: the turn-taint classification (KOP-311 items 3 and 4). It reads the
// operation-class map in semantics.go and the third-party-text override in third_party_text.go.
package tools

import "strings"

// slackReadTools return messages, names and profiles that Slack users wrote.
var slackReadTools = map[string]bool{
	"slack_list_channels":   true,
	"slack_list_users":      true,
	"slack_read_channel":    true,
	"slack_read_thread":     true,
	"slack_search_messages": true,
}

// TaintsTurn reports whether a tool's output was written by an outside author: mail,
// calendar events, web pages, Slack messages and MCP results. After such output enters a
// turn, the loop limits what the rest of the turn may do (KOP-311).
//
// It is narrower than ReturnsThirdPartyText on purpose. Workspace files and command output
// are still marked as data for the model, but they do not taint the turn. The operator's own
// workspace is not an outside author, and a taint on every file read would deny bash in most
// turns (decision of 2026-12-04).
func TaintsTurn(name string) bool {
	lower := strings.TrimSpace(strings.ToLower(name))
	if strings.HasPrefix(lower, "mcp__") || namedAsThirdPartyText(lower) || slackReadTools[lower] {
		return true
	}
	return OperationClassForName(lower) == OperationWebRead
}

// outwardSendTools send text, an invite or a reaction that another person sees.
var outwardSendTools = map[string]bool{
	"send_email":            true,
	"slack_post_message":    true,
	"slack_add_reaction":    true,
	"channel_send":          true,
	"calendar_create_event": true,
	"calendar_update_event": true,
	"calendar_cancel_event": true,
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
	if outwardSendTools[lower] {
		return true
	}
	return strings.HasPrefix(lower, "browser_") && OperationClassForName(lower) == OperationExecution
}
