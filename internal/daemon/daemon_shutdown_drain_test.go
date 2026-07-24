package daemon

import (
	"testing"

	"roboticus/internal/listen"
)

// Stop drains the worker WaitGroup with a bounded timeout and then UNCONDITIONALLY closes the store,
// MCP connections, and browser - whether or not the drain actually completed. The listen session is
// joined to that same WaitGroup, and a barge-in-interrupted turn may legitimately run for the whole
// barge-in quiesce budget while it reaps its process group before its dispatch goroutine returns. So
// the drain deadline must be at least that budget: if it gave up sooner (the old fixed 15s did, against
// a 30s quiesce budget), Stop would close those shared connections out from under a still-running turn,
// reopening the exact store/MCP/browser-closed-under-a-live-turn race the listen dispatch drain exists
// to prevent. This pins the two timeouts together so a future edit to either cannot silently reopen it.
func TestShutdownDrainCoversListenBargeInQuiesceBudget(t *testing.T) {
	if shutdownDrainTimeout < listen.DefaultQuiesceTimeout {
		t.Fatalf("shutdown drain timeout %v is shorter than the listen barge-in quiesce budget %v: Stop "+
			"would close the store, MCP, and browser while a barge-in-interrupted turn is still reaping under them",
			shutdownDrainTimeout, listen.DefaultQuiesceTimeout)
	}
}
