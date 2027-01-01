package tools

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// The defect this closes, measured from recorded state: recall_memory followed itself 33 times with
// a DIFFERENT query each time -- not a retry, an agent gathering facts one round trip apiece before
// it could start work. In the worst session ~19% of the call budget went on assembling context.
func TestRecallBatch_NormalizesTheGatheringSet(t *testing.T) {
	cases := []struct {
		name    string
		queries []string
		single  string
		want    []string
	}{
		{"batch alone", []string{"task brief", "candidate profile"}, "", []string{"task brief", "candidate profile"}},
		{"single alone", nil, "task brief", []string{"task brief"}},
		{"both merge", []string{"task brief"}, "document location", []string{"task brief", "document location"}},
		{"asking twice costs one lookup", []string{"task brief", "Task Brief", " task brief "}, "", []string{"task brief"}},
		{"a duplicate of the single form collapses too", []string{"document"}, "Document", []string{"document"}},
		{"empties are not queries", []string{"", "  ", "task brief"}, "", []string{"task brief"}},
		{"nothing asked, nothing returned", nil, "", nil},
	}
	for _, tc := range cases {
		got := normalizeQueries(tc.queries, tc.single, 0)
		if len(got) != len(tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
				break
			}
		}
	}
}

// Order is the order the agent asked in, because that is the order it reasons in and the answers
// are easier to use back in that order. A set would be cheaper and less useful.
func TestRecallBatch_PreservesTheOrderAsked(t *testing.T) {
	got := normalizeQueries([]string{"third", "first", "second"}, "", 0)
	want := []string{"third", "first", "second"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order not preserved: got %v, want %v", got, want)
		}
	}
}

// A batch exists to collapse round trips, not to let one call dump the store into the turn. An
// unbounded batch would trade a call-count problem for a context problem, which is the worse of the
// two: context bloat degrades every subsequent turn, while an extra call costs one.
func TestRecallBatch_IsBounded(t *testing.T) {
	many := make([]string, 40)
	for i := range many {
		many[i] = string(rune('a'+i%26)) + strings.Repeat("x", i) // distinct, so none collapse
	}
	got := normalizeQueries(many, "", 0)
	if len(got) != core.DefaultMemoryRecallBatchMax {
		t.Errorf("batch of 40 produced %d queries, want the auto cap of %d", len(got), core.DefaultMemoryRecallBatchMax)
	}
}

// Backward compatibility is load-bearing: every existing caller and every prompt in the wild passes
// a single `query`. A batch field that changed single-query behaviour would be a silent regression
// across the whole tool surface.
func TestRecallBatch_SingleQueryIsUnchanged(t *testing.T) {
	got := normalizeQueries(nil, "seat preference", 0)
	if len(got) != 1 || got[0] != "seat preference" {
		t.Errorf("the single-query form must be untouched, got %v", got)
	}
}

// 0 = auto, and a configured value must actually take effect. A cap that ignored its knob would be
// the configured-but-inert class: the operator sets it, nothing changes, and nothing says so.
func TestRecallBatch_CapIsOperatorConfigurable(t *testing.T) {
	many := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l"}
	if got := normalizeQueries(many, "", 3); len(got) != 3 {
		t.Errorf("configured cap of 3 produced %d queries", len(got))
	}
	if got := normalizeQueries(many, "", 0); len(got) != core.DefaultMemoryRecallBatchMax {
		t.Errorf("0 must resolve to auto (%d), got %d", core.DefaultMemoryRecallBatchMax, len(got))
	}
	if got := normalizeQueries(many, "", -1); len(got) != core.DefaultMemoryRecallBatchMax {
		t.Errorf("a negative cap must fall back to auto, not disable the batch entirely; got %d", len(got))
	}
}
