package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
)

// WHY. Live trace 2026-12-09: every recent keyword hit scored 1.00 (decay plus a flat boost,
// capped), so a raw fetched web page outranked the row that answered the question. Relevance must
// order hits of the same age.
func TestRankEpisodic_MoreRelevantHitRanksFirstAtTheSameAge(t *testing.T) {
	mr, _ := newScopeRetriever(t)
	cands := []episodicCandidate{
		{id: "weak", content: "weak match", ageDays: 0.5, fts: 0.2},
		{id: "strong", content: "strong match", ageDays: 0.5, fts: 0.8},
	}
	_, ids := mr.rankAndRenderEpisodicIDs(context.Background(), cands, nil, 0, 10000)
	if len(ids) != 2 || ids[0] != "strong" {
		t.Fatalf("want the stronger keyword match first, got %v", ids)
	}
}

// WHY. Record age is part of pertinence: of two equally relevant records that disagree, the newer
// one must rank first (a corrected time, a new address).
func TestRankEpisodic_NewerRanksFirstAtTheSameRelevance(t *testing.T) {
	mr, _ := newScopeRetriever(t)
	cands := []episodicCandidate{
		{id: "old", content: "standup at 09:15", ageDays: 21, fts: 0.5},
		{id: "new", content: "standup at 10:00", ageDays: 2, fts: 0.5},
	}
	_, ids := mr.rankAndRenderEpisodicIDs(context.Background(), cands, nil, 0, 10000)
	if len(ids) != 2 || ids[0] != "new" {
		t.Fatalf("want the newer record first, got %v", ids)
	}
}

// WHY. A keyword match must outrank a recent row that does not match the question at all, or the
// recency leg fills the band with whatever happened last.
func TestRankEpisodic_OldMatchOutranksRecentNonMatch(t *testing.T) {
	mr, _ := newScopeRetriever(t)
	cands := []episodicCandidate{
		{id: "recent", content: "unrelated chatter", ageDays: 0},
		{id: "match", content: "the answer", ageDays: 60, fts: 0.5},
	}
	_, ids := mr.rankAndRenderEpisodicIDs(context.Background(), cands, nil, 0, 10000)
	if len(ids) != 2 || ids[0] != "match" {
		t.Fatalf("want the old keyword match first, got %v", ids)
	}
}

// WHY. Live trace 2026-12-09: one oversized row ended the episodic band after a single line,
// although 36 smaller candidates fit the rest of the budget. A row that does not fit is skipped,
// not a reason to stop.
func TestRankEpisodic_RowOverTheBudgetDoesNotEndTheBand(t *testing.T) {
	mr, _ := newScopeRetriever(t)
	cands := []episodicCandidate{
		{id: "first", content: "first answer", ageDays: 0, fts: 1},
		{id: "huge", content: strings.Repeat("x", 500), ageDays: 0, fts: 0.9},
		{id: "small", content: "small answer", ageDays: 0, fts: 0.8},
	}
	_, ids := mr.rankAndRenderEpisodicIDs(context.Background(), cands, nil, 0, 100)
	if strings.Join(ids, ",") != "first,small" {
		t.Fatalf("want first and small in the band, huge skipped, got %v", ids)
	}
}

// WHY. Store copy f2b (2026-12-10): "what did I ask you to summarize and rate" missed the record
// "Asked: Summarize and rate the LinkedIn roles...", the first keyword match by far. C4 counts the
// vector leg in its fused relevance, and the tier then blended the raw cosine in a second time.
// Cosines to a question are flat (0.50 to 0.58 over all records), so the second count let any
// record with a slightly higher cosine and no keyword match outrank the answer.
func TestRankEpisodic_FusedSearchCountsTheVectorOnce(t *testing.T) {
	mr, s := newScopeRetriever(t)
	mr.config.Search = SearchHybridRRF
	ec := ngramEmbedClient()
	mr.SetEmbeddingClient(ec)
	for id, v := range map[string][]float32{"answer": {0.50, 0.866}, "vague": {0.58, 0.815}} {
		s.exec(`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
		        VALUES (?, 'episodic_memory', ?, 'x', ?, 2, ?)`, "e-"+id, id, db.EmbeddingToBlob(v), ec.CurrentEmbeddingVersion())
	}
	cands := []episodicCandidate{
		{id: "vague", content: "Asked: From the hike?", ageDays: 1, vec: 0.58},
		{id: "answer", content: "Asked: Summarize and rate the LinkedIn roles", ageDays: 1, fts: 1, vec: 0.50},
	}
	_, ids := mr.rankAndRenderEpisodicIDs(context.Background(), cands, []float32{1, 0}, AdaptiveHybridWeight(0), 10000)
	if len(ids) != 2 || ids[0] != "answer" {
		t.Fatalf("want the keyword match first, got %v", ids)
	}
}
