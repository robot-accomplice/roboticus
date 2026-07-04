package memory

import "strings"

// entityArticlePrefixes are leading determiners stripped during entity canonicalization so
// "The Ledger" and "ledger" resolve to the same knowledge-graph node.
var entityArticlePrefixes = []string{"the ", "a ", "an "}

// canonicalEntityKey normalizes an entity surface form to a canonical key for knowledge-graph
// NODE IDENTITY (entity linking): determiner/whitespace/case/punctuation variants of the same
// entity — "The Ledger", "ledger", "  Ledger. " — resolve to ONE node instead of several,
// so traversal (shortest-path / impact / dependencies) and seed matching span surface forms.
//
// It is deliberately CONSERVATIVE. It folds case, collapses internal whitespace, trims
// surrounding punctuation, and strips a single leading article — but it NEVER drops content
// words, so it will not merge "ledger" with "ledger service": silently collapsing two
// genuinely-distinct entities would corrupt the graph, a worse failure than leaving a
// determiner variant unlinked. It keys the in-memory projection only; stored knowledge_facts
// (and their dedup signatures) are unchanged, so this is non-destructive and reversible.
func canonicalEntityKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.Join(strings.Fields(s), " ") // collapse runs of internal whitespace to one space
	s = strings.Trim(s, `"'.,:;!?()[]{}`+"`")
	for _, art := range entityArticlePrefixes {
		if strings.HasPrefix(s, art) {
			s = strings.TrimSpace(s[len(art):])
			break
		}
	}
	return s
}
