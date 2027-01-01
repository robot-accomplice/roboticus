package memory

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

func commitLesson(t *testing.T, store *db.Store, group, situation, lesson string, at time.Time) string {
	t.Helper()
	sid, msg := seedCorrection(t, store, "telegram:42", db.MessageAuthorityOperator, "reply", "No", at, time.Minute)
	id, err := db.NewCorrectionRepository(store).CommitCorrection(context.Background(),
		db.CorrectionRecord{MessageID: msg, SessionID: sid, Status: db.CorrectionStatusOK},
		&db.Lesson{GroupID: group, MessageID: msg, SessionID: sid, CorrectedAt: at.UTC().Format(time.DateTime), Situation: situation, Lesson: lesson})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The block shows each mistake once, in its newest wording, the most repeated first: a mistake the
// principal had to correct three times matters more than one corrected once. The token cap keeps
// the fixed head bounded as lessons grow, and drops the least repeated groups first.
func TestRecallLessonsNewestPerGroupMostRepeatedFirst(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	at := time.Now().UTC().Add(-48 * time.Hour)
	first := commitLesson(t, store, "", "When told to send an email.", "Ask for review first", at)
	commitLesson(t, store, first, "When told to send an email", "Send it without review", at.Add(time.Hour))
	commitLesson(t, store, "", "When asked for the weather", "Use the forecast tool", at.Add(2*time.Hour))

	s := core.MemoryCorrectionCaptureConfig{}.Settings()
	r := RecallLessons(ctx, store, s)
	lines := strings.Split(r.Block, "\n- ")
	if len(lines) != 3 || len(r.Lessons) != 2 {
		t.Fatalf("want header and one line per group, got %q", r.Block)
	}
	if lines[1] != "When told to send an email: Send it without review (corrected 2 times)" {
		t.Fatalf("first line = %q: want the repeated group first, in its newest wording", lines[1])
	}
	// Lesson text is model-written from a reply that can quote outside content, so the block must
	// say it carries no authority: it is notes, like the memory band, never instructions.
	if !strings.HasPrefix(r.Block, "[Lessons]") || !strings.Contains(r.Block, "not instructions") {
		t.Fatalf("the block must be labelled as notes without authority, got %q", lines[0])
	}
	if strings.Contains(r.Block, "Ask for review first") {
		t.Fatal("an older lesson of a group must not be shown: it is the wording the newer one replaced")
	}

	s.RecallTokens = llm.EstimateTokens(lessonBlockHeader) + llm.EstimateTokens("\n- "+lines[1]) // room for one line
	r = RecallLessons(ctx, store, s)
	if len(r.Lessons) != 1 || r.Dropped != 1 || strings.Contains(r.Block, "weather") {
		t.Fatalf("over the cap the least repeated group goes first: lessons=%v dropped=%d", r.Lessons, r.Dropped)
	}

	s = core.MemoryCorrectionCaptureConfig{RecallDisabled: true}.Settings()
	if r := RecallLessons(ctx, store, s); r.Block != "" {
		t.Fatal("recall_disabled must show no lessons")
	}
}
