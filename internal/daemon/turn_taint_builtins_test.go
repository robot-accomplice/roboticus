package daemon

import (
	"slices"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

// KOP-311: an unclassified tool taints the turn (fail closed), and a tainted turn denies bash.
// A framework tool that taints by accident therefore takes bash away from every turn that calls
// it. This list pins which default builtin tools taint, so a new tool forces a decision: an
// outside author, or one of the framework's own (tools.ownTextTools).
func TestBuiltinTools_OnlyOutsideAuthorsTaintTheTurn(t *testing.T) {
	want := []string{"fetch_asset"} // downloads a file from the web
	var got []string
	for _, n := range BuiltinToolNames(cfgWithTelegram(true)) {
		if agenttools.TaintsTurn(n) {
			got = append(got, n)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("builtin tools that taint the turn = %v, want %v", got, want)
	}
}
