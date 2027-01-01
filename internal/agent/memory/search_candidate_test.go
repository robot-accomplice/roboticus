package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// WHY. A recall run recorded under a candidate name that retrieval did not use would put a false
// point in the bake-off matrix. An unknown name must fail before any case runs. The empty name is
// the decided default (C4), and "current" stays C1, so a curve line names the search that ran.
func TestParseSearchCandidate(t *testing.T) {
	if c, err := ParseSearchCandidate(""); err != nil || c != SearchHybridRRF || c.RecordID() != "C4" {
		t.Fatalf("empty name: want the default hybrid-rrf (C4), got %q %q %v", c, c.RecordID(), err)
	}
	if c, err := ParseSearchCandidate("current"); err != nil || c != SearchCurrent || c.RecordID() != "C1" {
		t.Fatalf("current: want C1, got %q %q %v", c, c.RecordID(), err)
	}
	for name, id := range map[string]string{"keyword-any": "C2", "vector-exact": "C3", "hybrid-rrf": "C4"} {
		if c, err := ParseSearchCandidate(name); err != nil || c.RecordID() != id {
			t.Fatalf("%s: want %s, got %q %v", name, id, c.RecordID(), err)
		}
	}
	_, err := ParseSearchCandidate("vector-ann")
	if err == nil || !strings.Contains(err.Error(), "current (C1)") {
		t.Fatalf("want an error that lists the built candidates, got %v", err)
	}
}

// WHY. The bake-off reads every candidate's runs from one curve file. A line without the leg, or
// with a leg the retriever did not use, cannot be placed in the matrix.
func TestEvaluateRecall_RecordsTheRetrieversLeg(t *testing.T) {
	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), testutil.TempStore(t))
	score := evaluateOne(context.Background(), mr, "s", nil, 2048)
	if score.Leg != string(SearchDefault) {
		t.Fatalf("want leg %q on the curve line, got %q", SearchDefault, score.Leg)
	}
}

// WHY. C2 is only a candidate if it recalls what C1 misses through the same write path, and it
// must not lose a case C1 has. Measured 2026-12-09: 5 of 8 on the fixture (C1: 2) and 4 of 6 on
// the time fixture (C1: 1). The three fixture misses are the facts the write path never stored
// (the reply was "Okay." or similar, finding F1). The two time misses are ordering: the replaced
// standup time and the newer printer jam rank above the answer, so age does not yet order
// contradicting records for C2 either.
// After the sliding freshness score (2026-12-09) the time fixture is 5 of 6: the corrected invoice
// address ranks first. With time windows ("yesterday", "last month") it was recorded as 6 of 6.
// Corrected 2026-12-15: 4 of 6. The 6 came from a tie. Two fixture sessions are both one day old,
// and the cross-session "Previously:" line took whichever summary SQLite returned for equal
// updated_at. A run that crossed a second boundary got 4, which failed local CI once. The tie now
// goes to the later write, so the score no longer depends on timing. The two misses are real:
// keyword-any does not find "Kestrel" for "which hotel am I staying at" (the stored text says
// "you are at"), and the A3 summary on the Previously line sits above the Ricoh answer for "last
// month", because that line ignores the time window.
func TestRecallEvaluation_KeywordAny(t *testing.T) {
	for _, tc := range []struct {
		path  string
		floor int
	}{
		{"testdata/recall/fixture.json", 5},
		{"testdata/recall/time.json", 4},
	} {
		if score := runRecallFixture(t, tc.path, SearchKeywordAny); score.Hits < tc.floor || score.Leg != string(SearchKeywordAny) {
			t.Fatalf("%s: want at least %d hits under leg %s, got %d under %s", tc.path, tc.floor, SearchKeywordAny, score.Hits, score.Leg)
		}
	}
}
