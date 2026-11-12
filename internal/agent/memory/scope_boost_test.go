package memory

import (
	"context"
	"math"
	"testing"

	"kopos/internal/db"
)

// A boost is a soft preference (the PM role's project/issue/person scopes). It may reorder
// evidence but must never remove any. These tests drive applyScopeBoost directly with
// hand-made fused evidence, so each ranking outcome is caused by the boost alone.

var projectX = db.Scope{Kind: "project", ID: "x"}

func boostCtx(scopes ...db.Scope) context.Context {
	cs := make([]ScopeConstraint, len(scopes))
	for i, s := range scopes {
		cs[i] = ScopeConstraint{Scope: s, Mode: ScopeBoost}
	}
	return WithScopes(context.Background(), cs...)
}

func semanticEvidence(id string, score float64) Evidence {
	return Evidence{
		Content: id, SourceTier: TierSemantic, SourceTable: "semantic_memory", SourceID: id,
		Score: score, FusionScore: score,
	}
}

func tagScopes(t *testing.T, s scopeSeeder, layer, id string, scopes ...db.Scope) {
	t.Helper()
	for _, sc := range scopes {
		if err := db.NewMemoryScopeRepository(s.store).TagMemoryScope(context.Background(), layer, id, sc); err != nil {
			t.Fatalf("tag: %v", err)
		}
	}
}

func TestScopeBoost_LiftsMatchingRowAboveHigherScoringRow(t *testing.T) {
	mr, s := newScopeRetriever(t)
	tagScopes(t, s, "semantic_memory", "tagged", projectX)
	in := []Evidence{semanticEvidence("plain", 1.0), semanticEvidence("tagged", 0.9)}

	out, sum := mr.applyScopeBoost(boostCtx(projectX), in)

	if len(out) != 2 {
		t.Fatalf("a boost must remove nothing: got %d rows", len(out))
	}
	if out[0].SourceID != "tagged" {
		t.Fatalf("boosted row must outrank a higher-scoring unscoped row: order %s,%s", out[0].SourceID, out[1].SourceID)
	}
	want := 0.9 * DefaultScopeBoostMultiplier
	if math.Abs(out[0].FusionScore-want) > 1e-9 || math.Abs(out[0].Score-want) > 1e-9 {
		t.Errorf("boosted score = %v / %v, want %v", out[0].FusionScore, out[0].Score, want)
	}
	if out[1].FusionScore != 1.0 {
		t.Errorf("unmatched row score changed: %v", out[1].FusionScore)
	}
	if sum.Touched != 1 || sum.Considered != 2 || sum.Constraints != 1 {
		t.Errorf("summary = %+v, want touched 1, considered 2, constraints 1", sum)
	}
}

func TestScopeBoost_NoConstraintsLeavesEvidenceUnchanged(t *testing.T) {
	mr, s := newScopeRetriever(t)
	tagScopes(t, s, "semantic_memory", "tagged", projectX)
	in := []Evidence{semanticEvidence("plain", 1.0), semanticEvidence("tagged", 0.9)}

	out, sum := mr.applyScopeBoost(context.Background(), in)

	if out[0].SourceID != "plain" || out[1].FusionScore != 0.9 {
		t.Errorf("no constraints must not change order or score: %+v", out)
	}
	if sum != (ScopeBoostSummary{}) {
		t.Errorf("summary must be empty with no constraints, got %+v", sum)
	}
}

func TestScopeBoost_IgnoresFilterConstraints(t *testing.T) {
	mr, s := newScopeRetriever(t)
	tagScopes(t, s, "semantic_memory", "tagged", projectX)
	in := []Evidence{semanticEvidence("plain", 1.0), semanticEvidence("tagged", 0.9)}

	out, _ := mr.applyScopeBoost(filterCtx(projectX), in)

	if out[0].SourceID != "plain" || out[1].FusionScore != 0.9 {
		t.Errorf("a filter constraint must not boost: %+v", out)
	}
}

// Each matched boost constraint multiplies once, so a row that fits more of the asked context
// ranks above a row that fits less.
func TestScopeBoost_MultipliesOncePerMatchedConstraint(t *testing.T) {
	mr, s := newScopeRetriever(t)
	tagScopes(t, s, "semantic_memory", "both", projectX, principalA)
	tagScopes(t, s, "semantic_memory", "one", projectX)
	tagScopes(t, s, "semantic_memory", "other", principalB)
	in := []Evidence{semanticEvidence("both", 1.0), semanticEvidence("one", 1.0), semanticEvidence("other", 1.0)}

	out, _ := mr.applyScopeBoost(boostCtx(projectX, principalA), in)

	got := map[string]float64{}
	for _, e := range out {
		got[e.SourceID] = e.FusionScore
	}
	m := DefaultScopeBoostMultiplier
	if math.Abs(got["both"]-m*m) > 1e-9 || math.Abs(got["one"]-m) > 1e-9 || got["other"] != 1.0 {
		t.Errorf("scores = %v, want both=%v one=%v other=1", got, m*m, m)
	}
	if out[0].SourceID != "both" || out[1].SourceID != "one" {
		t.Errorf("order = %s,%s,%s", out[0].SourceID, out[1].SourceID, out[2].SourceID)
	}
}

func TestScopeBoost_ConfigMultiplierOverridesDefault(t *testing.T) {
	mr, s := newScopeRetriever(t)
	mr.config.Fusion.ScopeBoostMultiplier = 2.0
	tagScopes(t, s, "semantic_memory", "tagged", projectX)

	out, _ := mr.applyScopeBoost(boostCtx(projectX), []Evidence{semanticEvidence("tagged", 1.0)})

	if out[0].FusionScore != 2.0 {
		t.Errorf("score = %v, want 2.0 from the configured multiplier", out[0].FusionScore)
	}
}

// Evidence with no row identity (procedural and working lines) cannot be looked up. It stays
// where it is and is counted, so a missing boost is visible in the trace.
func TestScopeBoost_CountsEvidenceWithoutRowIdentity(t *testing.T) {
	mr, _ := newScopeRetriever(t)
	in := []Evidence{
		{Content: "line", SourceTier: TierProcedural, Score: 1.0, FusionScore: 1.0},
		{Content: "multi", SourceTier: TierSemantic, SourceTable: "semantic_memory", SourceID: "a,b", Score: 0.5, FusionScore: 0.5},
	}

	out, sum := mr.applyScopeBoost(boostCtx(projectX), in)

	if len(out) != 2 || out[0].FusionScore != 1.0 || out[1].FusionScore != 0.5 {
		t.Errorf("unresolvable evidence must be unchanged: %+v", out)
	}
	if sum.Unresolved != 2 || sum.Touched != 0 {
		t.Errorf("summary = %+v, want unresolved 2, touched 0", sum)
	}
}

// A soft boost fails open: if the scope lookup fails, rows keep their scores. It cannot leak,
// because a boost never grants access.
func TestScopeBoost_LookupFailureBoostsNothing(t *testing.T) {
	mr, _ := newScopeRetriever(t)
	_ = mr.store.Close()
	in := []Evidence{semanticEvidence("plain", 1.0), semanticEvidence("tagged", 0.9)}

	out, sum := mr.applyScopeBoost(boostCtx(projectX), in)

	if len(out) != 2 || out[0].SourceID != "plain" || sum.Touched != 0 || !sum.LookupFailed {
		t.Errorf("lookup failure must leave order alone and be flagged: out=%+v sum=%+v", out, sum)
	}
}

// Episodic rendering reports the row ids in the order it emitted them, so boost can find each
// rendered line's row.
func TestRankAndRenderEpisodicIDs_ReturnsIDsInEmittedOrder(t *testing.T) {
	mr, _ := newScopeRetriever(t)
	cands := []episodicCandidate{
		{id: "old", content: "old row", ageDays: 400},
		{id: "new", content: "new row", ageDays: 1},
	}

	text, ids := mr.rankAndRenderEpisodicIDs(context.Background(), cands, nil, 0, 10000)

	if len(ids) != 2 || ids[0] != "new" || ids[1] != "old" {
		t.Fatalf("ids = %v, want [new old]", ids)
	}
	if text != mr.rankAndRenderEpisodic(context.Background(), cands, nil, 0, 10000) {
		t.Errorf("the wrapper must render the same text")
	}
}

func TestWrapTierEntriesWithRefs_AttachesIDsOnlyWhenLinesAlign(t *testing.T) {
	raw := "- (sim=0.80) first\n- (sim=0.70) second\n"
	got := wrapTierEntriesWithRefs(TierEpisodic, RetrievalHybrid, raw, "episodic_memory", []string{"e1", "e2"})
	if got[0].scopeRowID != "e1" || got[1].scopeRowID != "e2" || got[0].scopeLayer != "episodic_memory" {
		t.Errorf("ids not attached: %+v", got)
	}
	// A misaligned count (a row whose content spans lines) must attach nothing, never guess.
	bad := wrapTierEntriesWithRefs(TierEpisodic, RetrievalHybrid, raw, "episodic_memory", []string{"e1"})
	if bad[0].scopeRowID != "" || bad[1].scopeRowID != "" {
		t.Errorf("misaligned ids must not attach: %+v", bad)
	}
}

// Instrumentation (RCA): a call's metrics record which constraints applied and what the boost
// touched, so a thin or reordered recall can be traced to its scope inputs afterwards.
func TestRetrieveWithMetrics_RecordsScopeConstraintsAndBoost(t *testing.T) {
	mr, s := newScopeRetriever(t)
	for _, c := range classes() {
		id := "met-" + c[0] + c[1]
		s.exec(`INSERT INTO semantic_memory (id, category, key, value) VALUES (?, 'fact', ?, ?)`, id, "k"+c[1], scopeQuery+" "+c[1])
		s.tag("semantic_memory", id, c[0])
	}
	ctx := WithScopes(context.Background(),
		ScopeConstraint{Scope: principalA, Mode: ScopeFilter},
		ScopeConstraint{Scope: projectX, Mode: ScopeBoost})
	tagScopes(t, s, "semantic_memory", "met-a"+markA, projectX)

	_, m := mr.RetrieveWithMetrics(ctx, "sess", scopeQuery, 2000)

	if len(m.ScopeFilters) != 1 || m.ScopeFilters[0] != "principal:a" {
		t.Errorf("ScopeFilters = %v, want [principal:a]", m.ScopeFilters)
	}
	if len(m.ScopeBoosts) != 1 || m.ScopeBoosts[0] != "project:x" {
		t.Errorf("ScopeBoosts = %v, want [project:x]", m.ScopeBoosts)
	}
	if m.ScopeBoostTouched != 1 {
		t.Errorf("ScopeBoostTouched = %d, want 1", m.ScopeBoostTouched)
	}
}

func TestRetrieveWithMetrics_NoConstraintsRecordsNoScopeFields(t *testing.T) {
	mr, _ := newScopeRetriever(t)
	_, m := mr.RetrieveWithMetrics(context.Background(), "sess", scopeQuery, 2000)
	if m.ScopeFilters != nil || m.ScopeBoosts != nil || m.ScopeBoostTouched != 0 || m.ScopeFilterDropped != 0 {
		t.Errorf("scope metrics must be empty without constraints: %+v", m)
	}
}
