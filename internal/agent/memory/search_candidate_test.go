package memory

import (
	"context"
	"strings"
	"testing"

	"kopos/testutil"
)

// WHY. A recall run recorded under a candidate name that retrieval did not use would put a false
// point in the bake-off matrix. An unknown name must fail before any case runs, and the empty name
// must mean the current search, so an old curve line and a new default run compare.
func TestParseSearchCandidate(t *testing.T) {
	for _, name := range []string{"", "current"} {
		c, err := ParseSearchCandidate(name)
		if err != nil || c != SearchCurrent || c.RecordID() != "C1" {
			t.Fatalf("%q: want current (C1), got %q %q %v", name, c, c.RecordID(), err)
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
	score := EvaluateRecall(context.Background(), mr, "s", nil, 2048)
	if score.Leg != string(SearchCurrent) {
		t.Fatalf("want leg %q on the curve line, got %q", SearchCurrent, score.Leg)
	}
}
