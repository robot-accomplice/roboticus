package mail

import (
	"testing"
	"time"
)

func TestImapDateSince(t *testing.T) {
	now := time.Date(2026, time.June, 12, 15, 0, 0, 0, time.UTC)
	if got := imapDateSince(now, 10); got != "02-Jun-2026" {
		t.Fatalf("imapDateSince(10d) = %q, want 02-Jun-2026", got)
	}
	if got := imapDateSince(now, 0); got != "" {
		t.Fatalf("imapDateSince(0) = %q, want empty (no date scope)", got)
	}
	if got := imapDateSince(now, -3); got != "" {
		t.Fatalf("imapDateSince(negative) = %q, want empty", got)
	}
}

func TestParseHeaderDate(t *testing.T) {
	header := "From: a@b.com\nSubject: Hi\nDate: Thu, 12 Jun 2026 14:00:00 +0000\n"
	if got := parseHeaderDate(header); got != "Thu, 12 Jun 2026 14:00:00 +0000" {
		t.Fatalf("parseHeaderDate = %q", got)
	}
	if got := parseHeaderDate("From: a@b.com\nSubject: Hi\n"); got != "" {
		t.Fatalf("parseHeaderDate(no date) = %q, want empty", got)
	}
}
