package llm

import "testing"

func TestVisionEvidenceMemo_EvictsOldEntries(t *testing.T) {
	memo := newVisionEvidenceMemo()
	memo.maxEntries = 2

	memo.Put("first", "visible first", "vision/one")
	memo.Put("second", "visible second", "vision/one")
	memo.Put("third", "visible third", "vision/one")

	if _, _, ok := memo.Get("first"); ok {
		t.Fatalf("expected oldest vision evidence to be evicted")
	}
	if got, _, ok := memo.Get("second"); !ok || got != "visible second" {
		t.Fatalf("expected second entry to remain, got %q ok=%v", got, ok)
	}
	if got, _, ok := memo.Get("third"); !ok || got != "visible third" {
		t.Fatalf("expected newest entry to remain, got %q ok=%v", got, ok)
	}
}
