package vecmath

import (
	"math"
	"testing"
)

func TestCosineSimilarity_KnownAngles(t *testing.T) {
	cases := []struct {
		name string
		a, b []float32
		want float64
	}{
		{"identical vectors are 1", []float32{1, 2, 3}, []float32{1, 2, 3}, 1},
		{"opposite vectors are -1", []float32{1, 2, 3}, []float32{-1, -2, -3}, -1},
		{"orthogonal vectors are 0", []float32{1, 0}, []float32{0, 1}, 0},
		{"magnitude does not matter", []float32{1, 1}, []float32{5, 5}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := CosineSimilarity(c.a, c.b); math.Abs(got-c.want) > 1e-9 {
				t.Errorf("CosineSimilarity = %v, want %v", got, c.want)
			}
		})
	}
}

// Every degenerate input returns 0 rather than NaN. Callers RANK by this value, and a NaN sorts
// wrongly and silently instead of failing where it can be seen.
func TestCosineSimilarity_DegenerateInputsAreZeroNotNaN(t *testing.T) {
	cases := []struct {
		name string
		a, b []float32
	}{
		{"mismatched lengths", []float32{1, 2, 3}, []float32{1, 2}},
		{"both empty", []float32{}, []float32{}},
		{"nil", nil, nil},
		{"one zero vector", []float32{0, 0, 0}, []float32{1, 2, 3}},
		{"both zero vectors", []float32{0, 0}, []float32{0, 0}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := CosineSimilarity(c.a, c.b)
			if math.IsNaN(got) {
				t.Fatalf("got NaN; a NaN score sorts wrongly and silently")
			}
			if got != 0 {
				t.Errorf("CosineSimilarity = %v, want 0", got)
			}
		})
	}
}

// THE ONE REAL DIFFERENCE among the seven implementations this replaced. Two of them checked each
// norm for zero separately, then divided by sqrt(normA)*sqrt(normB). When one magnitude is very
// large and the other very small, BOTH norms are non-zero while their product underflows to zero --
// so those two divided by zero and produced +Inf, and the score ranked above every real match.
// Checking the denominator actually about to be divided by is what makes that impossible.
func TestCosineSimilarity_UnderflowingDenominatorDoesNotProduceInf(t *testing.T) {
	tiny := []float32{1e-30, 0}
	huge := []float32{1e30, 0}

	got := CosineSimilarity(tiny, huge)
	if math.IsInf(got, 0) || math.IsNaN(got) {
		t.Fatalf("CosineSimilarity = %v; a non-finite score is worse than a wrong one, because it "+
			"sorts to the top of a ranked result set", got)
	}
	if got < -1.0000001 || got > 1.0000001 {
		t.Errorf("CosineSimilarity = %v, want a value in [-1, 1]", got)
	}
}

func TestCosineSimilarityF64_MatchesTheFloat32Form(t *testing.T) {
	a32, b32 := []float32{0.5, -1.25, 3}, []float32{2, 0.75, -1}
	a64, b64 := []float64{0.5, -1.25, 3}, []float64{2, 0.75, -1}

	g32, g64 := CosineSimilarity(a32, b32), CosineSimilarityF64(a64, b64)
	if math.Abs(g32-g64) > 1e-9 {
		t.Errorf("float32 form = %v, float64 form = %v: the two must agree on values exactly "+
			"representable in both", g32, g64)
	}
	if CosineSimilarityF64([]float64{1}, []float64{1, 2}) != 0 {
		t.Error("mismatched lengths must be 0 in the float64 form too")
	}
}
