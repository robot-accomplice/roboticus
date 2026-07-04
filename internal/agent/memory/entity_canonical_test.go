package memory

import "testing"

func TestCanonicalEntityKey(t *testing.T) {
	cases := map[string]string{
		"The Ledger":      "ledger",
		"ledger":          "ledger",
		"  Ledger. ":      "ledger",
		"a Service":       "service",
		"an Object":       "object",
		"Ledger  Service": "ledger service", // internal whitespace collapsed; content word kept
		`"the ledger"`:    "ledger",
		"THE LEDGER":      "ledger",
	}
	for in, want := range cases {
		if got := canonicalEntityKey(in); got != want {
			t.Errorf("canonicalEntityKey(%q) = %q, want %q", in, got, want)
		}
	}
	// Safety invariant: distinct content words must NEVER merge (no silent over-merge).
	if canonicalEntityKey("ledger") == canonicalEntityKey("ledger service") {
		t.Error("must not merge 'ledger' and 'ledger service' — that would corrupt the graph")
	}
}

// A fact about "The Ledger" must make surface-form variants resolve to the same node, so
// graph traversal and node lookups span determiner/case/punctuation variants (entity linking).
func TestKnowledgeGraph_EntityLinkingUnifiesSurfaceForms(t *testing.T) {
	g := NewKnowledgeGraph([]GraphFactRow{
		{Subject: "The Ledger", Relation: "relates_to", Object: "Payments"},
	})
	for _, variant := range []string{"ledger", "The Ledger", "  LEDGER. ", "the ledger"} {
		if !g.HasNode(variant) {
			t.Errorf("HasNode(%q) = false; surface variants must resolve to one node", variant)
		}
	}
	// A genuinely different entity must stay distinct.
	if g.HasNode("ledger service") {
		t.Error(`"ledger service" must be a distinct node from "ledger"`)
	}
}
