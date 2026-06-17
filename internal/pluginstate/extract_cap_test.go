package pluginstate

import (
	"bytes"
	"strings"
	"testing"
)

// TestCopyEntryWithinBudget pins the v1.2.0 audit HIGH zip-bomb guard: archive
// extraction debits a shared decompressed-byte budget and fails closed once a
// (possibly tiny) archive inflates past the cap.
func TestCopyEntryWithinBudget_FailsClosedOverBudget(t *testing.T) {
	budget := int64(10)
	var out bytes.Buffer
	err := copyEntryWithinBudget(&out, strings.NewReader(strings.Repeat("A", 50)), &budget)
	if err == nil {
		t.Fatal("expected extract-cap error when a single entry exceeds the budget")
	}
}

func TestCopyEntryWithinBudget_DebitsAcrossEntries(t *testing.T) {
	budget := int64(20)
	var out bytes.Buffer
	if err := copyEntryWithinBudget(&out, strings.NewReader("hello"), &budget); err != nil {
		t.Fatalf("within-budget copy failed: %v", err)
	}
	if out.String() != "hello" {
		t.Fatalf("content = %q, want hello", out.String())
	}
	if budget != 15 {
		t.Fatalf("budget after 5 bytes = %d, want 15", budget)
	}
	// A second entry that pushes the running total over the remaining budget fails.
	if err := copyEntryWithinBudget(&out, strings.NewReader(strings.Repeat("B", 16)), &budget); err == nil {
		t.Fatal("expected cap error once cumulative output exceeds the budget")
	}
}
