package models

import (
	"strings"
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

// KOP-52: A zero-evidence model must display "--" for rank, quality, grade, and
// unexercised intents (never "0%" or "F"), and sort after measured models alphabetically.
func TestUnmeasuredModelRowDisplayAndSort(t *testing.T) {
	rows := []comparisonRow{
		{Model: "anthropic/claude-sonnet-4", ObservedIntents: 0},
		{Model: "ollama/measured-low", ObservedIntents: 2, AvgQuality: 0.10, Intent: map[string]float64{"TOOL_USE": 0.10}},
		{Model: "anthropic/claude-haiku", ObservedIntents: 0},
	}
	sortComparisonRows(rows)
	if rows[0].Model != "ollama/measured-low" {
		t.Fatalf("measured model must rank ahead of unmeasured models, got %q first", rows[0].Model)
	}
	if rows[1].Model != "anthropic/claude-haiku" || rows[2].Model != "anthropic/claude-sonnet-4" {
		t.Fatalf("unmeasured models must sort alphabetically after measured models, got %q, %q", rows[1].Model, rows[2].Model)
	}

	out := captureStdout(t, func() {
		printModelComparisonRows("Model Comparison", []comparisonRow{
			{Model: "anthropic/claude-sonnet-4", ObservedIntents: 0},
		}, false, false)
	})
	if strings.Contains(out, " 0%") {
		t.Fatalf("unmeasured model must not show 0%% in quality or intent columns:\n%s", out)
	}
	if strings.Contains(out, "#1") {
		t.Fatalf("unmeasured model must show -- rank, not #1:\n%s", out)
	}
	if !strings.Contains(out, "0/7") || !strings.Contains(out, "--") {
		t.Fatalf("unmeasured model must show 0/7 evidence and -- cells:\n%s", out)
	}
}
