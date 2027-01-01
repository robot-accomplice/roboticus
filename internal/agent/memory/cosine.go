package memory

import "roboticus/internal/vecmath"

// CosineSimilarity computes the cosine similarity between two vectors.
// Returns 0.0 if either vector is zero-length or all-zeros.
func CosineSimilarity(a, b []float32) float64 {
	return vecmath.CosineSimilarity(a, b)
}
