package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"kopos/internal/session"
	"kopos/testutil"
)

type recallFixture struct {
	Conversations [][]struct {
		User      string `json:"user"`
		Assistant string `json:"assistant"`
	} `json:"conversations"`
	Cases []RecallCase `json:"cases"`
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
	raw, err := os.ReadFile("testdata/recall/fixture.json")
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
		sess := session.New(fmt.Sprintf("recall-told-%d", i), "agent-1", "agent")
		for _, turn := range conv {
			sess.AddUserMessage(turn.User)
			sess.AddAssistantMessage(turn.Assistant, nil)
			mm.IngestTurn(ctx, sess)
		}
		mm.PromoteSessionSummary(ctx, sess.ID)
	}
	pipe := NewConsolidationPipeline()
	pipe.MinInterval = 0
	pipe.Run(ctx, store)

	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	score := EvaluateRecall(ctx, mr, "recall-asked", fx.Cases, 2048)
	for _, r := range score.Results {
		t.Logf("%-14s hit=%-5v tier=%-10s band=%d tokens", r.ID, r.Hit, r.Tier, r.Tokens)
	}
	t.Logf("recall %d/%d", score.Hits, score.Cases)
	if score.Hits < recallBaselineHits {
		t.Fatalf("recall fell below the baseline: %d < %d", score.Hits, recallBaselineHits)
	}
}

// WHY. A scorer that counts every case as a hit, or none, would make the curve meaningless.
func TestEvaluateRecall_CountsOnlyAnswersThatReachTheBand(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SeedSemanticMemory(t, store, "infra", "prod-region", "production runs in eu-central-1")
	mr := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store)
	score := EvaluateRecall(context.Background(), mr, "s", []RecallCase{
		{ID: "present", Query: "production region", Expect: []string{"EU-CENTRAL-1"}},
		{ID: "absent", Query: "production region", Expect: []string{"us-east-2"}},
	}, 2048)
	if score.Hits != 1 || !score.Results[0].Hit || score.Results[1].Hit || score.Results[0].Tier != "semantic" {
		t.Fatalf("want only the present answer counted, from the semantic tier: %+v", score)
	}
}
