package memory

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// Source extraction adds many facts from mail, all newer than the principal's and often richer in
// the words of a question. Each tier must still find the principal's own rows: a search that cuts
// every row to one top N, or a scan of the newest N rows, gives all N places to the outside rows
// (2026-12-16: the principal's flight date and payroll alert dropped out of the band).
func TestRetrieve_OutsideRowsDoNotCrowdOutThePrincipalsOwn(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	settings := DefaultRetrievalConfig().Settings
	// More outside rows than one search keeps, and than one scan of typed facts reads.
	outsideRows := settings.GraphScanRows + settings.CandidateLimit
	for i := range outsideRows {
		exec(`INSERT INTO semantic_memory (id, category, key, value, confidence, provenance, source_label)
			VALUES (?, 'fact', ?, ?, 0.9, 'outside', 'outside:read_mail')`,
			fmt.Sprintf("out-%d", i), fmt.Sprintf("o%d", i),
			fmt.Sprintf("Outside text read with read_mail: when the parcel arrives, parcel shipment parcel tracking, the parcel arrives %d", i))
		exec(`INSERT INTO knowledge_facts (id, subject, relation, object, source_table, speaker, updated_at)
			VALUES (?, ?, 'tracks', 'parcel courier', 'tool_calls', 'outside:read_mail', datetime('now'))`,
			fmt.Sprintf("kf-out-%d", i), fmt.Sprintf("shipment %d", i))
	}
	exec(`INSERT INTO semantic_memory (id, category, key, value, confidence, provenance)
		VALUES ('own-fact', 'fact', 'own', 'The principal expects the parcel from Simon Keller on Friday.', 0.8, 'observed')`)
	exec(`INSERT INTO knowledge_facts (id, subject, relation, object, source_table, speaker, updated_at)
		VALUES ('kf-own', 'principal', 'awaits', 'parcel from Simon Keller', 'session_messages', 'telegram:1', datetime('now', '-30 days'))`)
	exec(`INSERT INTO episodic_memory (id, classification, content, importance, created_at)
		VALUES ('own-episode', 'conversation', 'Asked: tell me when the parcel arrives | Answered: I will watch for the parcel notice.', 5, datetime('now', '-30 days'))`)
	// A few episodes match the question better, so a search over every table holds some episodes
	// and its episodic fallback does not run; the principal's episode must still be found.
	for i := range 3 {
		exec(`INSERT INTO episodic_memory (id, classification, content, importance, created_at) VALUES (?, 'conversation', ?, 5, datetime('now', '-40 days'))`,
			fmt.Sprintf("decoy-%d", i), fmt.Sprintf("Asked: when does the parcel arrive, parcel parcel arrive %d | Answered: unknown.", i))
	}
	// Newer episodes on other topics fill the recency leg, so only the search can find the episode.
	for i := range settings.CandidateLimit + 5 {
		exec(`INSERT INTO episodic_memory (id, classification, content, importance) VALUES (?, 'conversation', ?, 5)`,
			fmt.Sprintf("filler-%d", i), fmt.Sprintf("Asked: weather report %d | Answered: sunny.", i))
	}

	sessionID := db.NewID()
	exec(`INSERT INTO sessions (id, agent_id, status) VALUES (?, 'test', 'active')`, sessionID)
	band, _ := NewRetriever(DefaultRetrievalConfig(), DefaultTierBudget(), store).
		RetrieveWithMetrics(ctx, sessionID, "when does the parcel arrive", 8192)

	for _, want := range []string{
		"expects the parcel from Simon Keller",      // semantic tier, own pool
		"principal awaits parcel from Simon Keller", // typed fact, own scan window
		"tell me when the parcel arrives",           // episodic tier, own table pool
	} {
		if !strings.Contains(band, want) {
			t.Errorf("the band lacks the principal's own row %q; band:\n%s", want, band)
		}
	}
	if !strings.Contains(band, "Outside text read with read_mail") {
		t.Errorf("the band lacks every outside row; the split must keep both pools:\n%s", band)
	}
}

// Two facts that match a question equally: the principal's ranks first, because a fact from
// outside text ranks at memory.outside_rank_weight of its score. At weight 1 the order would be
// the id order, which puts the outside fact first here.
func TestRankKnowledgeFacts_OutsideWeightFavoursThePrincipalsFact(t *testing.T) {
	facts := []graphFactRow{
		{ID: "a-outside", Subject: "parcel", Relation: "arrives", Object: "friday", Confidence: 0.8, Outside: "read_mail"},
		{ID: "b-own", Subject: "parcel", Relation: "arrives", Object: "monday", Confidence: 0.8},
	}
	if got := rankKnowledgeFactsForQuery(facts, "parcel arrives", RetrievalHybrid, 2, 1); got[0].ID != "a-outside" {
		t.Fatalf("fixture: at weight 1 the tie should break by id, got %s first", got[0].ID)
	}
	if got := rankKnowledgeFactsForQuery(facts, "parcel arrives", RetrievalHybrid, 2, 0.7); got[0].ID != "b-own" {
		t.Fatalf("at weight 0.7 the outside fact still ranks first: %+v", got)
	}
}
