package textutil

import (
	"reflect"
	"testing"
)

// WHY. Memory extraction works on one sentence at a time. A splitter that keeps a whole model reply
// as one unit let a relation extractor store a 3,839-char "relation" (2026-12-09 RCA); one that cuts
// "Dr. Priya" stores an uncompletable fragment.
func TestSentences(t *testing.T) {
	got := Sentences("We arrived on the fifth.  Ask Dr. Priya Venkataraman! Is it 3.5 km?\n- **Car return by 16:00** (plan accordingly)\n\n**Flight: 17:15**")
	want := []string{
		"We arrived on the fifth.",
		"Ask Dr. Priya Venkataraman!",
		"Is it 3.5 km?",
		"- **Car return by 16:00** (plan accordingly)",
		"**Flight: 17:15**",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}
