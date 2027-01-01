package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// WHY. On a live instance (2026-12-09) the only record of what memory reached the model was the
// first three evidence items that an episode summary keeps. That sample said no semantic fact
// was ever injected, and it could not say whether the sample was the cause. The learning curve the
// dreaming plan measures needs the whole band of each turn, item by item, in the turn's trace.
func TestRetrieve_RecordsEveryInjectedItemInTheTrace(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SeedSemanticMemory(t, store, "travel", "return-flight", "return flight to Geneva on 12 December")

	tracer := &fixtureTracer{}
	ctx := WithRetrievalTracer(context.Background(), tracer)
	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)

	// Every word is in the fact: the keyword leg ANDs the words of the query (SanitizeFTSQuery), and
	// this store has no embeddings. The test is about recording the band, not about recall.
	text := mr.Retrieve(ctx, "s1", "return flight Geneva", 2048)
	if !strings.Contains(text, "Geneva") {
		t.Fatalf("fixture did not reach the band, so the test proves nothing: %q", text)
	}

	got, ok := tracer.get(RetrievalBandKey)
	if !ok {
		t.Fatalf("no %s annotation; entries: %+v", RetrievalBandKey, tracer.entries)
	}
	band, ok := got.(RetrievalBand)
	if !ok {
		t.Fatalf("%s has type %T, want RetrievalBand", RetrievalBandKey, got)
	}
	found := false
	for _, it := range band.Items {
		if it.Tier == "semantic" && strings.Contains(it.Preview, "Geneva") {
			found = true
			if it.ID == "" || it.Table == "" || it.Tokens <= 0 {
				t.Fatalf("item lacks its identity or cost: %+v", it)
			}
			// The rendered row no longer shows the retrieval leg (F7), so the trace must keep it.
			if it.Via == "" {
				t.Fatalf("item lacks the retrieval leg that found it: %+v", it)
			}
		}
	}
	if !found {
		t.Fatalf("the injected semantic fact is not in the recorded band: %+v", band.Items)
	}
	if band.Tokens <= 0 || band.Budget != 2048 {
		t.Fatalf("band totals not recorded: tokens=%d budget=%d", band.Tokens, band.Budget)
	}
}
