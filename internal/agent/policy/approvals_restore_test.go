package policy

import (
	"testing"
	"time"
)

// An unreadable timestamp leaves the request EXPIRED, not extended. The stored row decides how
// long a request lives; a parse failure must never grant it more time.
func TestParseApprovalTime_FailsToTheZeroTime(t *testing.T) {
	if got := ParseApprovalTime("not a time"); !got.IsZero() {
		t.Fatalf("got %v, want the zero time", got)
	}
	want := time.Date(2026, 11, 23, 13, 38, 15, 0, time.UTC)
	if got := ParseApprovalTime("2026-11-23T13:38:15Z"); !got.Equal(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
