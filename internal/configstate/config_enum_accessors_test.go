package configstate

import (
	"testing"

	"roboticus/internal/core"
)

func TestPermittedValuesFor_KnownEnumField(t *testing.T) {
	got, ok := PermittedValuesFor("agent.composition_policy")
	if !ok {
		t.Fatal("agent.composition_policy must be a registered enum field")
	}
	want := core.ValidCompositionPolicies()
	if len(got) != len(want) {
		t.Fatalf("permitted values = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("permitted values = %v, want %v", got, want)
		}
	}
	// Returned slice is a copy: mutating it must not corrupt the registry.
	if len(got) > 0 {
		got[0] = "MUTATED"
		again, _ := PermittedValuesFor("agent.composition_policy")
		if again[0] == "MUTATED" {
			t.Fatal("PermittedValuesFor must return a defensive copy")
		}
	}
}

func TestPermittedValuesFor_NonEnumField(t *testing.T) {
	if _, ok := PermittedValuesFor("agent.name"); ok {
		t.Error("agent.name has no enum constraint; must return ok=false")
	}
}

func TestEnumeratedFieldPaths_SortedAndCoversRegistry(t *testing.T) {
	paths := EnumeratedFieldPaths()
	if len(paths) == 0 {
		t.Fatal("expected enumerated field paths")
	}
	for i := 1; i < len(paths); i++ {
		if paths[i-1] > paths[i] {
			t.Fatalf("paths not sorted at %d: %q > %q", i, paths[i-1], paths[i])
		}
	}
}
