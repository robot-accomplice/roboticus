package mail

import (
	"testing"
	"time"
)

// The "last N days" window must be enforced client-side: Duncan reported a days=1 request
// returned messages ~8 days old (the server's SEARCH SINCE was not strictly honored), which
// made the caller's "from the last N days" label false. withinWindow drops the stragglers.
func TestWithinWindow_EnforcesDaysBound(t *testing.T) {
	now := time.Now()
	cutoff := now.AddDate(0, 0, -1) // "last 1 day"

	if withinWindow(now.AddDate(0, 0, -8).Format(time.RFC1123Z), cutoff) {
		t.Errorf("an 8-day-old message must be dropped from a 1-day window (the reported bug)")
	}
	if !withinWindow(now.Format(time.RFC1123Z), cutoff) {
		t.Errorf("a message from today must be kept in a 1-day window")
	}
	// Unparseable date is KEPT (it already passed the server SINCE; don't drop a legit message).
	if !withinWindow("this is not a date", cutoff) {
		t.Errorf("an unparseable Date header must be kept (conservative), got dropped")
	}
	// A zero cutoff (no window requested) keeps everything.
	if !withinWindow(now.AddDate(0, 0, -100).Format(time.RFC1123Z), time.Time{}) {
		t.Errorf("no window (zero cutoff) must keep everything")
	}
}
