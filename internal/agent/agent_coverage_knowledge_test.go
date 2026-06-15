// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"fmt"
	"testing"
)

func TestKnowledgeGraph_AddAndQuery(t *testing.T) {
	kg := NewKnowledgeGraph()

	kg.AddFact(Fact{ID: "1", Subject: "Go", Relation: "is_a", Object: "language", Confidence: 0.9})
	kg.AddFact(Fact{ID: "2", Subject: "Go", Relation: "created_by", Object: "Google", Confidence: 0.95})
	kg.AddFact(Fact{ID: "3", Subject: "Rust", Relation: "is_a", Object: "language", Confidence: 0.9})

	if kg.FactCount() != 3 {
		t.Errorf("FactCount = %d, want 3", kg.FactCount())
	}

	bySubject := kg.QueryBySubject("Go")
	if len(bySubject) != 2 {
		t.Errorf("QueryBySubject('Go') = %d facts, want 2", len(bySubject))
	}

	byRelation := kg.QueryByRelation("is_a")
	if len(byRelation) != 2 {
		t.Errorf("QueryByRelation('is_a') = %d facts, want 2", len(byRelation))
	}

	// Empty queries.
	if len(kg.QueryBySubject("Python")) != 0 {
		t.Error("QueryBySubject for unknown subject should return empty")
	}
	if len(kg.QueryByRelation("invented_at")) != 0 {
		t.Error("QueryByRelation for unknown relation should return empty")
	}
}

func TestKnowledgeGraph_FormatForPrompt_BudgetTruncation(t *testing.T) {
	kg := NewKnowledgeGraph()
	for i := 0; i < 20; i++ {
		kg.AddFact(Fact{
			ID:         fmt.Sprintf("f%d", i),
			Subject:    "BigSubject",
			Relation:   fmt.Sprintf("rel_%d", i),
			Object:     fmt.Sprintf("obj_%d", i),
			Confidence: 0.9,
		})
	}

	// Full budget should return all facts.
	full := kg.FormatForPrompt("BigSubject", 10000)
	if full == "" {
		t.Error("full budget should return content")
	}

	// Small budget should return fewer facts (truncated).
	small := kg.FormatForPrompt("BigSubject", 20) // 20*4=80 chars
	if small == "" {
		t.Error("small budget should still return some content")
	}
	if len(small) >= len(full) {
		t.Error("small budget should return less content than full budget")
	}

	// Tiny budget (1 token = 4 chars) may return empty.
	tiny := kg.FormatForPrompt("BigSubject", 1)
	_ = tiny // just ensure no panic
}

func TestWithKnowledgeGraph_RoundTrip(t *testing.T) {
	kg := NewKnowledgeGraph()
	kg.AddFact(Fact{ID: "1", Subject: "test", Relation: "for", Object: "coverage"})

	ctx := WithKnowledgeGraph(context.Background(), kg)
	got := KnowledgeGraphFromContext(ctx)
	if got == nil {
		t.Fatal("KnowledgeGraphFromContext returned nil")
	}
	if got.FactCount() != 1 {
		t.Errorf("FactCount = %d, want 1", got.FactCount())
	}
}

func TestKnowledgeGraphFromContext_Missing(t *testing.T) {
	got := KnowledgeGraphFromContext(context.Background())
	if got != nil {
		t.Error("should return nil for context without KnowledgeGraph")
	}
}

// ---------------------------------------------------------------------------
// Learning extractor tests (mostly 0%)
// ---------------------------------------------------------------------------
