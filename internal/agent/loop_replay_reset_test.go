package agent

import "testing"

// TestResetBrowserReplayTracking is the fix for the functional-gate apply-step hang: a page read re-assigns element
// refs, so a browser-action replay-success keyed on a ref (e.g. browser_click:{"ref":"e5"}) is stale
// after a read and must not suppress a legitimate re-click on the freshly-read page. Non-browser
// replay tracking (a true non-idempotent effect like send_message) must survive the read.
func TestResetBrowserReplayTracking(t *testing.T) {
	l := &Loop{successfulCalls: map[string]int{
		`browser_click:{"ref":"e5"}`: 1,
		`browser_type:{"ref":"e7"}`:  1,
		"send_message:external:x":    1,
	}}
	l.resetBrowserReplayTracking()
	if _, ok := l.successfulCalls[`browser_click:{"ref":"e5"}`]; ok {
		t.Error("browser_click replay tracking must be cleared after a read (refs are re-assigned)")
	}
	if _, ok := l.successfulCalls[`browser_type:{"ref":"e7"}`]; ok {
		t.Error("browser_type replay tracking must be cleared after a read")
	}
	if _, ok := l.successfulCalls["send_message:external:x"]; !ok {
		t.Error("non-browser replay tracking must survive a browser read (real non-idempotent effect)")
	}
}
