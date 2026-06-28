package models

import (
	"testing"

	"roboticus/internal/modelbench"
)

// comparisonQualityCells must not present an UNMEASURED model as a failing one.
// WHY: "GRADE F / 0%" for a model with zero benchmark evidence reads as "tested and
// failed" and steers the user away from a model that simply has not been exercised.
func TestComparisonQualityCells(t *testing.T) {
	// Unmeasured (no observed intents) -> unrated + dash, NOT F / 0%.
	if g, q := comparisonQualityCells(0, 0); g != modelbench.QualitativeGradeUnrated || q != "--" {
		t.Fatalf("unmeasured -> (%q,%q), want (unrated, --)", g, q)
	}
	// A measured model keeps its real grade + percent.
	if g, q := comparisonQualityCells(5, 0.82); g == modelbench.QualitativeGradeUnrated || q != "82%" {
		t.Fatalf("measured -> (%q,%q), want a real grade + 82%%", g, q)
	}
}
