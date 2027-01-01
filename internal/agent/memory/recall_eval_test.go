package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

type recallFixture struct {
	Conversations []struct {
		DaysAgo int `json:"days_ago"`
		Turns   []struct {
			User      string `json:"user"`
			Assistant string `json:"assistant"`
		} `json:"turns"`
	} `json:"conversations"`
	Cases []RecallCase `json:"cases"`
}

// runRecallFixture feeds the fixture's conversations through IngestTurn and session archival,
// ages the rows each conversation wrote by its days_ago, runs curation, and asks the cases from a
// new session. WHY the ageing: record age is part of pertinence, and a store where every row was
// written in the same second cannot show whether retrieval prefers the newer of two values.
func runRecallFixture(t *testing.T, path string, search SearchCandidate) RecallScore {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fx recallFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	store := testutil.TempStore(t)
	ctx := context.Background()
	mm := NewManager(DefaultConfig(), store)
	for i, conv := range fx.Conversations {
		marks := memoryRowMarks(t, store)
		sess := session.New(fmt.Sprintf("recall-told-%d", i), "agent-1", "agent")
		for _, turn := range conv.Turns {
			sess.AddUserMessage(turn.User)
			sess.AddAssistantMessage(turn.Assistant, nil)
			mm.IngestTurn(ctx, sess)
		}
		mm.PromoteSessionSummary(ctx, sess.ID)
		ageMemoryRows(t, store, marks, conv.DaysAgo)
	}
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.Run(ctx, store)

	cfg := DefaultRetrievalConfig()
	cfg.Search = search
	mr := NewRetriever(cfg, DefaultTierBudget(), store)
	score := evaluateOne(ctx, mr, "recall-asked", fx.Cases, 2048)
	for _, r := range score.Results {
		t.Logf("%-18s hit=%-5v tier=%-10s outranked_by=%-12s band=%d tokens", r.ID, r.Hit, r.Tier, r.Outranked, r.Tokens)
	}
	t.Logf("recall %d/%d", score.Hits, score.Cases)
	return score
}

// agedMemoryTables are the tables a conversation writes rows to, with their time columns.
var agedMemoryTables = map[string][]string{
	"episodic_memory": {"created_at"},
	"semantic_memory": {"created_at", "updated_at"},
}

// memoryRowMarks returns the highest rowid of each aged table, so the rows a conversation adds can
// be found after it.
func memoryRowMarks(t *testing.T, store *db.Store) map[string]int64 {
	t.Helper()
	marks := map[string]int64{}
	for table := range agedMemoryTables {
		var m int64
		if err := store.QueryRowContext(context.Background(), `SELECT COALESCE(MAX(rowid), 0) FROM `+table).Scan(&m); err != nil {
			t.Fatal(err)
		}
		marks[table] = m
	}
	return marks
}

func ageMemoryRows(t *testing.T, store *db.Store, marks map[string]int64, daysAgo int) {
	t.Helper()
	if daysAgo == 0 {
		return
	}
	for table, cols := range agedMemoryTables {
		for _, col := range cols {
			if _, err := store.ExecContext(context.Background(),
				`UPDATE `+table+` SET `+col+` = datetime('now', ?) WHERE rowid > ?`,
				fmt.Sprintf("-%d days", daysAgo), marks[table]); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// recallBaselineHits is the recall of the fixture through the real write path at the start of
// the dreaming plan (2026-12-09). WHY a floor: the plan's phases must raise this number, and no
// change may lower it without the test saying so. Raise the floor when a change raises recall.
//
// The baseline is 2 of 8, and only 1 is earned. The write path stores the assistant reply, not
// what the principal said, so a fact acknowledged with "Okay." is lost. The keyword leg needs every
// word of the question to match, so most natural questions miss. The dentist hit is the
// "Previously:" line of the working state, which shows whatever the question is.
const recallBaselineHits = 2

// WHY. The learning curve is only worth something if it measures the path a real turn takes:
// the principal states a fact in one session and asks for it in a later one. This test feeds the
// synthetic conversations through IngestTurn and session archival, runs curation, and then asks
// the questions from a new session.
func TestRecallEvaluation_FixtureBaseline(t *testing.T) {
	score := runRecallFixture(t, "testdata/recall/fixture.json", SearchCurrent)
	if score.Hits < recallBaselineHits {
		t.Fatalf("recall fell below the baseline: %d < %d", score.Hits, recallBaselineHits)
	}
}

// WHY. A scorer that counts every case as a hit, or none, would make the curve meaningless.
func TestEvaluateRecall_CountsOnlyAnswersThatReachTheBand(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SeedSemanticMemory(t, store, "infra", "prod-region", "production runs in eu-central-1")
	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	score := evaluateOne(context.Background(), mr, "s", []RecallCase{
		{ID: "present", Query: "production region", Expect: []string{"EU-CENTRAL-1"}},
		{ID: "absent", Query: "production region", Expect: []string{"us-east-2"}},
	}, 2048)
	if score.Hits != 1 || !score.Results[0].Hit || score.Results[1].Hit || score.Results[0].Tier != "semantic" {
		t.Fatalf("want only the present answer counted, from the semantic tier: %+v", score)
	}
}

// WHY. Record age is part of pertinence: a band that shows the replaced value first leads the
// model to answer with it. A case with an outranked answer must count as a miss, and a band that
// shows the current value first must still count as a hit even when the old value is present
// (the past stays recallable).
func TestScoreRecallCase_StaleValueBeforeTheAnswerIsAMiss(t *testing.T) {
	c := RecallCase{ID: "standup", Expect: []string{"10:00"}, Outranks: []string{"09:15"}}
	for _, tc := range []struct {
		text string
		hit  bool
		by   string
	}{
		{"- standup moved to 09:15\n- correction: standup is at 10:00\n", false, "09:15"},
		{"- correction: standup is at 10:00\n- standup moved to 09:15\n", true, ""},
		{"- correction: standup is at 10:00\n", true, ""},
		{"- standup moved to 09:15\n", false, ""},
	} {
		res := scoreRecallCase(c, tc.text, RetrievalBand{})
		if res.Hit != tc.hit || res.Outranked != tc.by {
			t.Fatalf("%q: want hit=%v outranked_by=%q, got %+v", tc.text, tc.hit, tc.by, res)
		}
	}
}

// recallTimeBaselineHits is the recall of the time fixture with the current search (C1) on
// 2026-12-09. WHY a floor: it is the time set of the memory search bake-off; each candidate is
// measured against it, and no change may lower it without the test saying so.
//
// The baseline is 1 of 6, and it is not earned: the hit is the "Previously:" line of the working
// state, which shows the last session whatever the question is. The rows are stored and aged: one-word
// queries ("Quillfern", "Trieste", "printer") find them. With "standup", the replaced 09:15 ranks
// above the corrected 10:00, so age does not yet order contradicting records.
const recallTimeBaselineHits = 1

// WHY. Record age is part of pertinence (docs/decisions/2026-12-09-memory-search.md): a corrected
// value must rank above the one it replaced, a current stay above an ended one, and a question
// with time in it must prefer records from that time, while the past stays recallable.
func TestRecallEvaluation_TimeBaseline(t *testing.T) {
	score := runRecallFixture(t, "testdata/recall/time.json", SearchCurrent)
	if score.Hits < recallTimeBaselineHits {
		t.Fatalf("time recall fell below the baseline: %d < %d", score.Hits, recallTimeBaselineHits)
	}
}

// WHY. Latency is scored from the p95 of a run; an off-by-one would score the maximum or a lower
// rank and move the candidate's latency score.
func TestP95Micros_NearestRank(t *testing.T) {
	var rs []RecallResult
	for i := int64(1); i <= 20; i++ {
		rs = append(rs, RecallResult{Micros: i})
	}
	if got := p95Micros(rs); got != 19 {
		t.Fatalf("p95 of 1..20: want 19, got %d", got)
	}
	if got := p95Micros(rs[:1]); got != 1 {
		t.Fatalf("p95 of one case: want 1, got %d", got)
	}
}

// WHY. Precision is a bake-off criterion: a candidate that fills the band with noise costs the
// model context for nothing. Only items holding an expected value count, and an answer past
// the 120-character trace preview still counts.
func TestScoreRecallCase_PrecisionCountsAnsweringItems(t *testing.T) {
	long := strings.Repeat("filler ", 30) + "we live in Geneva"
	band := RetrievalBand{Tokens: 100, Items: []RetrievalBandItem{
		{Tier: "episodic", Tokens: 30, Preview: long[:120], text: long},
		{Tier: "semantic", Tokens: 70, Preview: "unrelated", text: "unrelated"},
	}}
	res := scoreRecallCase(RecallCase{Expect: []string{"Geneva"}}, strings.ToLower(long), band)
	if !res.Hit || res.Tier != "episodic" || res.AnswerTokens != 30 {
		t.Fatalf("want a hit in episodic with 30 answer tokens, got %+v", res)
	}
	if p := bandPrecision([]RecallResult{res, {Tokens: 100}}); p != 0.15 {
		t.Fatalf("want 30 of 200 tokens, got %v", p)
	}
}

// evaluateOne runs the cases through one retriever.
func evaluateOne(ctx context.Context, mr RecallRetriever, sessionID string, cases []RecallCase, budget int) RecallScore {
	return EvaluateRecallLegs(ctx, []RecallRetriever{mr}, sessionID, cases, budget)[0]
}

// A missed case can only be explained from what retrieval returned: with WithRecallBand the result
// keeps that text, and without it the result stays small.
func TestRecallEvalKeepsTheBandOnlyWhenAsked(t *testing.T) {
	mr := fixedRetriever("Our flight leaves at 13:45.")
	cases := []RecallCase{{ID: "c", Query: "flight", Expect: []string{"13:45"}}}
	if got := EvaluateRecallLegs(context.Background(), []RecallRetriever{mr}, "s", cases, 100)[0].Results[0].Band; got != "" {
		t.Fatalf("band kept without asking: %q", got)
	}
	got := EvaluateRecallLegs(WithRecallBand(context.Background()), []RecallRetriever{mr}, "s", cases, 100)[0].Results[0].Band
	if got != "Our flight leaves at 13:45." {
		t.Fatalf("band = %q", got)
	}
}

type fixedRetriever string

func (f fixedRetriever) Retrieve(context.Context, string, string, int) string { return string(f) }
