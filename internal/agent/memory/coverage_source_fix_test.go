package memory

import (
	"strings"
	"testing"
)

// ── GAP 3B: classifier no longer mislabels non-financial content ─────────────
//
// Production evidence: 45 episodic_memory rows classified 'financial_event' whose
// CONTENT is non-financial (coding answers, capability blurbs, guard rejections).
// Root cause: the turn was tagged TurnFinancial from the USER message's wording,
// but the stored content is the ASSISTANT reply, which carries no financial
// signal. The fix gates the financial_event label on the stored content itself
// carrying a financial marker. This test proves the evidence shapes are no longer
// labeled financial_event, while genuinely-financial content still is.
func TestContentIsFinancial_RejectsNonFinancialEvidenceShapes(t *testing.T) {
	nonFinancial := []string{
		"To reverse a string in Go, iterate runes and swap ends.",
		"A nil pointer dereference panics; guard with a nil check before access.",
		"To design a memory-bounded LRU, use a hashmap plus a doubly linked list.",
		"Data races are caught by the -race detector at runtime.",
		"I am an autonomous AI agent that can help with a variety of tasks.",
		"Your previous response was rejected by the execution_truth guard.",
	}
	for _, c := range nonFinancial {
		if contentIsFinancial(c) {
			t.Errorf("contentIsFinancial(%q) = true, want false (non-financial)", c)
		}
	}

	financial := []string{
		"Transferred 50 USDC from the treasury wallet; balance updated.",
		"The current ETH price is $2000; payment confirmed.",
		"Wallet balance is now 12.4 SOL after the transfer.",
		"Treasury cost for the operation was 0.02 ETH.",
	}
	for _, c := range financial {
		if !contentIsFinancial(c) {
			t.Errorf("contentIsFinancial(%q) = false, want true (financial)", c)
		}
	}
}

// ── GAP 4B: extractor no longer chops response prose into fragment triples ────
//
// Production evidence: all 38 knowledge_facts rows were sentence-fragment triples
// (subject="I'll" relation="uses" object="the ghola tool to retrieve the late...";
// subject="To design a memory-bounded LRU" relation="uses" object="two data
// structures"). The " uses " / " use " marker fired inside coding-exercise prose,
// chopping a sentence into a meaningless subject|relation|object. The fix requires
// an entity-shaped subject so prose fragments stop being extracted, while real
// facts (entity subjects) still are.
func TestExtractKnowledgeFacts_RejectsFragmentTriples(t *testing.T) {
	garbage := []struct{ key, value string }{
		{"", "I'll use the ghola tool to retrieve the latest release notes from GitHub."},
		{"", "To design a memory-bounded LRU, I use two data structures."},
		{"", "we use a hashmap and a doubly linked list to track recency order here."},
		{"", "you should use the -race detector to catch data races at runtime."},
	}
	for _, g := range garbage {
		facts := extractKnowledgeFacts(g.key, g.value)
		if len(facts) != 0 {
			t.Errorf("extractKnowledgeFacts(%q) extracted fragment triples %+v, want none", g.value, facts)
		}
	}

	// Legitimate facts with entity-shaped subjects still extract.
	good := extractKnowledgeFacts("billing-service", "Billing Service depends on Ledger Service for invoice settlement.")
	if len(good) == 0 {
		t.Fatal("expected entity-subject fact to still extract")
	}
	var foundDepends bool
	for _, f := range good {
		if f.Relation == "depends_on" && f.Subject == "Billing Service" && strings.Contains(f.Object, "Ledger Service") {
			foundDepends = true
		}
	}
	if !foundDepends {
		t.Fatalf("expected depends_on fact, got %+v", good)
	}

	// A subjectHint (the semantic-memory key) supplies an entity subject even when
	// the left side is a fragment — that path must still produce a fact.
	withHint := extractKnowledgeFacts("Ledger Service", "the system uses Postgres for durable storage.")
	if len(withHint) == 0 {
		t.Fatalf("expected hinted fact to extract, got none")
	}
}
