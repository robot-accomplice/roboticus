package comparisonview

import (
	"context"
	"testing"
)

func TestReadComparison_NilStore(t *testing.T) {
	out := ReadComparison(context.Background(), nil)
	if out["measured_only"] != true {
		t.Error("measured_only must always be true (the surface is measured-only)")
	}
	models, ok := out["models"].([]any)
	if !ok || len(models) != 0 {
		t.Fatalf("nil store should yield empty models, got %v", out["models"])
	}
}
