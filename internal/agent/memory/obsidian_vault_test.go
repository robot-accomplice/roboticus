package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteKnowledgeVault(t *testing.T) {
	dir := t.TempDir()
	facts := []GraphFactRow{
		{Subject: "The Ledger", Relation: "depends_on", Object: "Payments"},
		{Subject: "ledger", Relation: "owned_by", Object: "Finance Team"}, // "ledger" unifies with "The Ledger"
		{Subject: "Payments", Relation: "uses", Object: "The Ledger"},
	}
	n, err := WriteKnowledgeVault(dir, facts)
	if err != nil {
		t.Fatalf("WriteKnowledgeVault: %v", err)
	}
	// Distinct entities: ledger, payments, finance team -> 3 ("The Ledger" and "ledger" unify).
	if n != 3 {
		t.Fatalf("wrote %d entity notes, want 3", n)
	}

	ledger, err := os.ReadFile(filepath.Join(dir, "ledger.md"))
	if err != nil {
		t.Fatalf("read ledger note: %v", err)
	}
	s := string(ledger)
	if !strings.Contains(s, "type: knowledge-entity") {
		t.Errorf("note missing frontmatter:\n%s", s)
	}
	// Both relations of the unified entity are present as wikilinks to slug-named notes.
	if !strings.Contains(s, "depends_on [[payments]]") {
		t.Errorf("missing depends_on wikilink:\n%s", s)
	}
	if !strings.Contains(s, "owned_by [[finance-team]]") {
		t.Errorf("missing owned_by wikilink (spaces slugged):\n%s", s)
	}

	// Wholesale rebuild: a run with fewer entities drops the stale notes.
	if _, err := WriteKnowledgeVault(dir, []GraphFactRow{{Subject: "solo", Relation: "x", Object: "target"}}); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ledger.md")); !os.IsNotExist(err) {
		t.Error("stale ledger.md must be removed on wholesale rebuild")
	}
	if _, err := os.Stat(filepath.Join(dir, "solo.md")); err != nil {
		t.Errorf("new entity note must exist after rebuild: %v", err)
	}
}
