package modelbench

import (
	"math"
	"testing"
)

func TestQualitativeGradeFromPercent(t *testing.T) {
	tests := []struct {
		name  string
		score float64
		want  string
	}{
		{name: "unrated nan", score: math.NaN(), want: QualitativeGradeUnrated},
		{name: "f below d", score: 59.99, want: QualitativeGradeF},
		{name: "d minus lower half", score: 60.00, want: QualitativeGradeDMinus},
		{name: "d upper half", score: 65.00, want: QualitativeGradeD},
		{name: "c minus lower half", score: 74.99, want: QualitativeGradeCMinus},
		{name: "c upper half", score: 75.00, want: QualitativeGradeC},
		{name: "b minus lower half", score: 84.99, want: QualitativeGradeBMinus},
		{name: "b upper half", score: 85.00, want: QualitativeGradeB},
		{name: "a minus lower half", score: 94.99, want: QualitativeGradeAMinus},
		{name: "a upper half", score: 95.00, want: QualitativeGradeA},
		{name: "a perfect", score: 100.00, want: QualitativeGradeA},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := QualitativeGradeFromPercent(tt.score); got != tt.want {
				t.Fatalf("QualitativeGradeFromPercent(%v) = %q, want %q", tt.score, got, tt.want)
			}
		})
	}
}

func TestQualitativeGradeFromFraction(t *testing.T) {
	if got := QualitativeGradeFromFraction(0.84); got != QualitativeGradeBMinus {
		t.Fatalf("QualitativeGradeFromFraction(0.84) = %q, want %q", got, QualitativeGradeBMinus)
	}
}

func TestSplitGrade(t *testing.T) {
	tests := []struct {
		grade        string
		wantLetter   string
		wantModifier string
	}{
		{grade: "A", wantLetter: "A", wantModifier: ""},
		{grade: "A-", wantLetter: "A", wantModifier: "-"},
		{grade: "C-", wantLetter: "C", wantModifier: "-"},
		{grade: "B+", wantLetter: "B", wantModifier: "+"},
		{grade: "F", wantLetter: "F", wantModifier: ""},
		{grade: QualitativeGradeUnrated, wantLetter: QualitativeGradeUnrated, wantModifier: ""},
	}
	for _, tt := range tests {
		letter, modifier := SplitGrade(tt.grade)
		if letter != tt.wantLetter || modifier != tt.wantModifier {
			t.Fatalf("SplitGrade(%q) = (%q, %q), want (%q, %q)", tt.grade, letter, modifier, tt.wantLetter, tt.wantModifier)
		}
	}
}

// TestFormatGradeAlignedLettersLineUp encodes WHY this helper exists: the base
// letter must always sit in column 0 and the +/- modifier in column 1 so that
// grades stack into aligned columns. A regression that re-introduces
// right-alignment (" A" vs "C-") would shift the letter and fail here.
func TestFormatGradeAlignedLettersLineUp(t *testing.T) {
	a := FormatGradeAligned(QualitativeGradeA)
	cMinus := FormatGradeAligned(QualitativeGradeCMinus)

	if len([]rune(a)) != 2 || len([]rune(cMinus)) != 2 {
		t.Fatalf("aligned grades must be 2 cells: %q (%d), %q (%d)", a, len([]rune(a)), cMinus, len([]rune(cMinus)))
	}
	if a[0] != 'A' || cMinus[0] != 'C' {
		t.Fatalf("letters must occupy cell 0: got %q and %q", a, cMinus)
	}
	if a != "A " {
		t.Fatalf("FormatGradeAligned(%q) = %q, want %q", QualitativeGradeA, a, "A ")
	}
	if cMinus != "C-" {
		t.Fatalf("FormatGradeAligned(%q) = %q, want %q", QualitativeGradeCMinus, cMinus, "C-")
	}
	if got := FormatGradeAligned("B+"); got != "B+" {
		t.Fatalf("FormatGradeAligned(%q) = %q, want %q", "B+", got, "B+")
	}
	if got := FormatGradeAligned(QualitativeGradeF); got != "F " {
		t.Fatalf("FormatGradeAligned(%q) = %q, want %q", QualitativeGradeF, got, "F ")
	}
}
