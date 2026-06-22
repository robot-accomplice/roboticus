package llm

import "testing"

// The numeric onProgress callback must fire at fine (per-percent) granularity so the
// download bar advances smoothly — distinct from the coarse 10%-step onStatus strings.
func TestProgressWriter_OnProgressIsFineGrained(t *testing.T) {
	var lastWritten int64
	var calls int
	pw := &progressWriter{total: 100, onProgress: func(written, total int64) {
		lastWritten = written
		calls++
	}}
	one := []byte{0}
	for i := 0; i < 100; i++ {
		if _, err := pw.Write(one); err != nil {
			t.Fatal(err)
		}
	}
	if calls < 50 {
		t.Fatalf("onProgress too coarse: %d calls over a 100-byte download (want per-percent)", calls)
	}
	if lastWritten != 100 {
		t.Fatalf("final progress reported %d bytes, want 100 (full download)", lastWritten)
	}
}

// A nil onProgress (every existing caller passes nil) must be a no-op, never a panic.
func TestProgressWriter_NilOnProgressSafe(t *testing.T) {
	pw := &progressWriter{total: 10}
	if _, err := pw.Write([]byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
}
