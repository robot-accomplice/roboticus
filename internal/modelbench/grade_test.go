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
