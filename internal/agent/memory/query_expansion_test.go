package memory

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// WHY. C7's value is that the model's words reach the keyword leg; its cost is a model call per
// retrieval, which the bake-off must see. Both must hold for a measurement to mean anything.
func TestExpandQuery_TermsReachTheKeywordQueryAndLoadIsRecorded(t *testing.T) {
	tracer := &fixtureTracer{}
	ctx := WithRetrievalTracer(context.Background(), tracer)
	mr := NewRetriever(RetrievalConfig{Search: SearchQueryExpansion}, DefaultTierBudget(), nil)
	mr.SetCompleter(&fixtureCompleter{resp: &llm.Response{Model: "m", Content: "trip, hotel\n- travel.", Usage: llm.Usage{InputTokens: 90, OutputTokens: 6}}})

	ctx = mr.expandQuery(ctx, "where are we on holiday")
	if q := mr.ftsQuery(ctx, "where are we on holiday"); !containsAll(q, `"hotel"*`, `"travel"*`, `"holiday"*`) {
		t.Fatalf("want the model's terms and the question's own in the keyword query, got %s", q)
	}
	v, _ := tracer.get(QueryExpansionKey)
	exp, ok := v.(QueryExpansion)
	if !ok || exp.Status != "succeeded" || exp.InputTokens != 90 || exp.OutputTokens != 6 || len(exp.Terms) != 3 {
		t.Fatalf("want the expansion and its load on the trace, got %+v", v)
	}
}

// WHY. A model failure must cost recall only: the keyword leg still runs on the question.
func TestExpandQuery_ModelFailureKeepsTheQuestion(t *testing.T) {
	tracer := &fixtureTracer{}
	ctx := WithRetrievalTracer(context.Background(), tracer)
	mr := NewRetriever(RetrievalConfig{Search: SearchQueryExpansion}, DefaultTierBudget(), nil)
	mr.SetCompleter(&fixtureCompleter{err: errors.New("down")})
	ctx = mr.expandQuery(ctx, "where are we on holiday")
	if q := mr.ftsQuery(ctx, "where are we on holiday"); !containsAll(q, `"holiday"*`) {
		t.Fatalf("want the question's terms, got %s", q)
	}
	if v, _ := tracer.get(QueryExpansionKey); v.(QueryExpansion).Status != "provider_error" {
		t.Fatalf("want provider_error recorded, got %+v", v)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
