package tools

import "testing"

// The taint source is outside authors only (decision of 2026-12-04). A file or a command output
// must not taint, or bash is denied in most turns.
func TestTaintsTurn(t *testing.T) {
	for name, want := range map[string]bool{
		"read_inbox": true, "search_mail": true, "calendar_list_events": true,
		"http_fetch": true, "web_search": true, "browser_read_page": true,
		"slack_read_thread": true, "slack_search_messages": true, "mcp__github__get_issue": true,
		"read_file": false, "list_directory": false, "bash": false, "recall_memory": false, "send_email": false, "query_table": false,
		// Fail closed: a tool nobody classified taints, like ReturnsThirdPartyText marks it.
		"some_new_connector_read": true,
	} {
		if got := TaintsTurn(name); got != want {
			t.Errorf("TaintsTurn(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestActsOutward(t *testing.T) {
	for name, want := range map[string]bool{
		"send_email": true, "slack_post_message": true, "channel_send": true, "calendar_cancel_event": true,
		"browser_click": true, "browser_type": true,
		// Code and file movers stay on the deny path.
		"browser_evaluate": false, "browser_run_code": false, "browser_file_upload": false, "browser_set_file_input": false,
		"browser_read_page": false, "bash": false, "draft_email": false,
	} {
		if got := ActsOutward(name); got != want {
			t.Errorf("ActsOutward(%q) = %v, want %v", name, got, want)
		}
	}
}
