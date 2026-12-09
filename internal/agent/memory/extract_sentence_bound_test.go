package memory

import (
	"strings"
	"testing"
)

// WHY. A relation lives inside one sentence. Before this bound, a multi-paragraph reply split at its
// first " uses " became one relation whose subject and object were the whole text around it (a
// 3,844-char reply gave a 3,839-char relation), which then filled the episode summary and pushed it
// past the episodic tier budget (RCA 2026-12-09).
func TestExtractKnowledgeFacts_RelationStaysInsideOneSentence(t *testing.T) {
	long := strings.Repeat("Here is the plan for the trip and the things to keep in mind. ", 20) +
		"The rental desk uses Hertz.\n" + strings.Repeat("- Return the car by 16:00 at the airport desk\n", 20)
	facts := extractKnowledgeFacts("", long)
	for _, f := range facts {
		if strings.Contains(f.Subject, "\n") || strings.Contains(f.Object, "\n") || len(f.Subject)+len(f.Object) > 200 {
			t.Fatalf("relation crosses a sentence: subject=%d chars object=%d chars", len(f.Subject), len(f.Object))
		}
	}
	if len(facts) == 0 {
		t.Fatal("the in-sentence relation 'The rental desk uses Hertz' must still be extracted")
	}
}
