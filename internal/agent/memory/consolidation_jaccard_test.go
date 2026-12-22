// Code organization: test file split by responsibility (~500-line cap).
package memory

import "testing"

func TestJaccardSimilarity_Boundaries(t *testing.T) {
	if s := jaccardSimilarity("hello world", "hello world"); s != 1.0 {
		t.Errorf("identical strings should have similarity 1.0, got %f", s)
	}
	if s := jaccardSimilarity("alpha beta", "gamma delta"); s != 0.0 {
		t.Errorf("disjoint strings should have similarity 0.0, got %f", s)
	}
	if s := jaccardSimilarity("", ""); s != 1.0 {
		t.Errorf("two empty strings should have similarity 1.0, got %f", s)
	}
	s := jaccardSimilarity("a b c", "b c d")
	if s <= 0 || s >= 1 {
		t.Errorf("partial overlap should be between 0 and 1, got %f", s)
	}
}
