package configstate

import (
	"testing"

	"roboticus/internal/core"
)

// The embedding selection is the framework's foundational correctness knob, so
// the settings UI must be able to elevate it. BuildSchema marks it Critical;
// this test fails if that elevation is dropped or the field paths drift.
func TestBuildSchema_MarksEmbeddingFieldsCritical(t *testing.T) {
	cfg := core.DefaultConfig()
	schema := BuildSchema(&cfg)
	fields, ok := schema["fields"].([]SchemaField)
	if !ok {
		t.Fatalf("schema fields type = %T, want []SchemaField", schema["fields"])
	}

	critical := map[string]bool{}
	for _, f := range fields {
		critical[f.Name] = f.Critical
	}

	for _, path := range []string{"memory.embedding_provider", "memory.embedding_model"} {
		seen, present := critical[path]
		if !present {
			t.Fatalf("schema is missing expected field %q", path)
		}
		if !seen {
			t.Fatalf("field %q must be marked Critical so the settings UI can elevate it", path)
		}
	}

	// An ordinary field must not be critical, or the flag is meaningless.
	if critical["agent.name"] {
		t.Fatal("agent.name should not be Critical")
	}
}
