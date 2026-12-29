package agent

import (
	"strings"
	"testing"
	"time"
)

// RECORDED 2026-12-08 on a live instance, two fresh turns a minute apart, both with
// "Local time: 2026-12-08T23:2x+01:00" in the request: "What's today's date?" answered
// "December 8, 2026 (Monday)" and "What day of the week is it today?" answered "Tuesday". The date
// was a Tuesday. The line gave only an RFC 3339 timestamp, so the model had to work out the weekday
// itself, and a small model does not do that reliably. The line names it.
func TestLocalTimeLine_NamesTheWeekday(t *testing.T) {
	at := time.Date(2026, 12, 8, 23, 24, 0, 0, time.FixedZone("", 3600))
	line := localTimeLine(at)
	if !strings.Contains(line, "Tuesday") {
		t.Fatalf("local time line %q does not name the weekday (Tuesday)", line)
	}
	if !strings.Contains(line, "2026-12-08T23:24:00+01:00") {
		t.Fatalf("local time line %q lost the RFC 3339 timestamp", line)
	}
}

func TestLocalTimeLine_TruncatesToMinuteForStablePrefix(t *testing.T) {
	tz := time.FixedZone("", 3600)
	a := time.Date(2026, 12, 8, 23, 24, 5, 0, tz)
	b := time.Date(2026, 12, 8, 23, 24, 59, 0, tz)
	if localTimeLine(a) != localTimeLine(b) {
		t.Fatalf("localTimeLine differed within the same minute:\n  a=%q\n  b=%q", localTimeLine(a), localTimeLine(b))
	}
}
