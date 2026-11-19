package tools

import "testing"

// The auto-approval check trusts only results the framework writes. A new or unknown tool must
// fall on the untrusted side, because a wrong "trusted" lets outside text approve a gated call.
func TestResultIsFrameworkAuthored_FailsClosed(t *testing.T) {
	cases := map[string]bool{
		"write_file":          true,  // ArtifactWrite: a path and a byte count
		"send_email":          true,  // DataWrite: a message id
		"get_runtime_context": true,  // RuntimeContextRead: the framework's own state
		"read_mail":           false, // third-party mail text
		"recall_memory":       false, // stored text can come from outside
		"compose-subagent":    false, // a subagent can read outside text
		"bash":                false, // command output is not framework text
		"web_search":          false,
		"no_such_tool":        false, // unknown fails closed
		"mcp__x__write_file":  false, // an MCP server writes its own reply
	}
	for name, want := range cases {
		if got := ResultIsFrameworkAuthored(name); got != want {
			t.Errorf("ResultIsFrameworkAuthored(%q) = %v, want %v", name, got, want)
		}
	}
}
