package agent

import (
	"testing"

	"roboticus/internal/llm"
)

// Lessons are part of the fixed head (docs/design/dreaming-corrections.md). They sit before the
// history, so the model reads them on every operator turn; and a turn whose lessons did not change
// must extend the previous request byte for byte, or every turn would re-read the whole prompt.
func TestLessons_FixedHeadKeepsTheCacheUntilALessonChanges(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-lessons")
	turn1 := []llm.Message{{Role: "user", Content: "Send the intro mail"}}
	cb1 := ledgerBuilder("[Active Memory] A", "g")
	cb1.SetLessons("Lessons: LESSON-ONE")
	req1 := cb1.buildRequestFromMessages(sess, turn1, nil)

	lesson, user := indexOfContent(req1.Messages, "LESSON-ONE"), indexOfContent(req1.Messages, "Send the intro mail")
	if lesson < 0 || lesson >= user || req1.Messages[lesson].ContextKind != llm.ContextKindLessons {
		t.Fatalf("the lesson block must be its own message ahead of the history: lesson=%d user=%d", lesson, user)
	}

	turn2 := append(append([]llm.Message{}, turn1...), llm.Message{Role: "assistant", Content: "Draft ready"}, llm.Message{Role: "user", Content: "Send it"})
	cb2 := ledgerBuilder("[Active Memory] B", "g")
	cb2.SetLessons("Lessons: LESSON-ONE")
	assertExtends(t, req1, cb2.buildRequestFromMessages(sess, turn2, nil))

	turn3 := append(append([]llm.Message{}, turn2...), llm.Message{Role: "assistant", Content: "Sent"}, llm.Message{Role: "user", Content: "Thanks"})
	cb3 := ledgerBuilder("[Active Memory] B", "g")
	cb3.SetLessons("Lessons: LESSON-ONE\n- LESSON-TWO")
	req3 := cb3.buildRequestFromMessages(sess, turn3, nil)
	if i := indexOfContent(req3.Messages, "LESSON-TWO"); i < 0 || i >= indexOfContent(req3.Messages, "Send the intro mail") {
		t.Fatalf("a new lesson must rebuild the head, not wait at the turn start: lesson=%d", i)
	}
}
