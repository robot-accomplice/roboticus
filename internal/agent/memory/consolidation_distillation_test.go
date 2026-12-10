package memory

import (
	"context"
	"testing"
	"time"

	"kopos/internal/db"
	"kopos/testutil"
)

// writeEpisodeSummary persists a reflection summary as episodic_memory for
// the distillation phase to consume.
func writeEpisodeSummary(t *testing.T, store *db.Store, summary *EpisodeSummary) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO episodic_memory (id, classification, content, content_json, importance)
		 VALUES (?, 'episode_summary', ?, ?, 8)`,
		db.NewID(), summary.FormatForStorage(), summary.JSON(),
	); err != nil {
		t.Fatalf("seed episode summary: %v", err)
	}
}

func TestParseEpisodeSummary_PullsEnrichedFields(t *testing.T) {
	summary := &EpisodeSummary{
		Goal:      "deploy",
		Outcome:   "success",
		Learnings: []string{"guard-triggered revision required before final answer"},
		OutcomePatterns: []EpisodeOutcomePattern{
			{Outcome: "success", Kind: "learning", Value: "guard-triggered revision required before final answer"},
		},
		FixPatterns:   []string{"shell: fail→success on retry"},
		EvidenceRefs:  []string{"cache TTL 24h"},
		ResultQuality: 0.9,
		Duration:      time.Second,
	}
	fields := parseEpisodeSummary(summary.FormatForStorage())
	if fields.Outcome != "success" {
		t.Fatalf("expected outcome=success, got %q", fields.Outcome)
	}
	if len(fields.Learnings) != 1 || fields.Learnings[0] != "guard-triggered revision required before final answer" {
		t.Fatalf("expected learning parsed, got %+v", fields.Learnings)
	}
	if len(fields.FixPatterns) != 1 || fields.FixPatterns[0] != "shell: fail→success on retry" {
		t.Fatalf("expected fix pattern parsed, got %+v", fields.FixPatterns)
	}
	if len(fields.OutcomePatterns) != 1 || fields.OutcomePatterns[0].Kind != "learning" {
		t.Fatalf("expected outcome pattern parsed, got %+v", fields.OutcomePatterns)
	}
	if !fields.HighQuality {
		t.Fatal("expected success outcome to mark HighQuality")
	}
}

func TestParseEpisodeSummaryStructured_PrefersJSONPayload(t *testing.T) {
	summary := &EpisodeSummary{
		Goal:      "deploy",
		Outcome:   "success",
		Learnings: []string{"guard-triggered revision required before final answer"},
		OutcomePatterns: []EpisodeOutcomePattern{
			{Outcome: "success", Kind: "learning", Value: "guard-triggered revision required before final answer"},
		},
		FixPatterns:   []string{"shell: fail→success on retry"},
		EvidenceRefs:  []string{"cache TTL 24h"},
		ResultQuality: 0.9,
	}

	fields := parseEpisodeSummaryStructured("Goal: stale | Outcome: failure", summary.JSON())
	if fields.Outcome != "success" {
		t.Fatalf("expected JSON outcome to win, got %q", fields.Outcome)
	}
	if len(fields.Learnings) != 1 || fields.Learnings[0] != "guard-triggered revision required before final answer" {
		t.Fatalf("expected JSON learnings, got %+v", fields.Learnings)
	}
	if !fields.HighQuality {
		t.Fatal("expected JSON quality to mark HighQuality")
	}
}

func TestPhaseEpisodeDistillation_PromotesReusableOutcomeSemantics(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:    "publish release note",
			Outcome: "success",
			OutcomePatterns: []EpisodeOutcomePattern{
				{Outcome: "success", Kind: "learning", Value: "obsidian_write succeeded for release-note publication"},
			},
			ResultQuality: 0.9,
		})
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:    "publish release note",
			Outcome: "failure",
			OutcomePatterns: []EpisodeOutcomePattern{
				{Outcome: "failure", Kind: "error_mode", Value: "permission denied writing outside workspace"},
			},
			ResultQuality: 0.2,
		})
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:    "publish release note",
			Outcome: "partial",
			OutcomePatterns: []EpisodeOutcomePattern{
				{Outcome: "partial", Kind: "failed_hypothesis", Value: "correction: the first vault path was wrong"},
			},
			ResultQuality: 0.55,
		})
	}

	pipeline := &ConsolidationPipeline{}
	promoted := pipeline.phaseEpisodeDistillation(ctx, store)
	if promoted == 0 {
		t.Fatal("expected promoted artifacts")
	}

	var count int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'procedural_outcome'`,
	).Scan(&count); err != nil {
		t.Fatalf("count procedural_outcome rows: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected 3 procedural_outcome rows, got %d", count)
	}
}

func TestPhaseEpisodeDistillation_PromotesRepeatedFixPattern(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Three successful episodes, each recording the same fix pattern.
	for i := 0; i < 3; i++ {
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:        "deploy",
			Outcome:     "success",
			FixPatterns: []string{"shell: fail→success on retry"},
		})
	}

	pipeline := &ConsolidationPipeline{}
	promoted := pipeline.phaseEpisodeDistillation(ctx, store)
	if promoted == 0 {
		t.Fatalf("expected at least one distilled fact, got 0")
	}

	var count int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'fix_pattern'`,
	).Scan(&count)
	if count != 1 {
		t.Fatalf("expected one fix_pattern row in semantic_memory, got %d", count)
	}

	// Running the phase again must not create duplicates — the ON CONFLICT
	// clause on (category, key) keeps it idempotent.
	_ = pipeline.phaseEpisodeDistillation(ctx, store)
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'fix_pattern'`,
	).Scan(&count)
	if count != 1 {
		t.Fatalf("expected idempotent distillation, got %d rows", count)
	}
}

// An evidence ref is memory or a tool result the turn retrieved, not what happened in it (dreaming
// plan F3). Promoting a ref seen in 3 episodes fed retrieved memory back in as a learned fact, so
// distillation promotes none, and retires the learned_fact rows it promoted before.
func TestPhaseEpisodeDistillation_PromotesNoEvidenceAndRetiresOld(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedSemantic(t, store, "lf1", "learned_fact", "learned_fact:old", "[procedural, 0.15] bash: 651/802 (81% success)", 0.8, nowStr())

	for i := 0; i < 3; i++ {
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:         "investigate outage",
			Outcome:      "success",
			EvidenceRefs: []string{"Billing cache TTL was set to 24h in release v2"},
		})
	}

	if promoted := (&ConsolidationPipeline{}).phaseEpisodeDistillation(ctx, store); promoted != 0 {
		t.Fatalf("promoted = %d from evidence refs, want 0", promoted)
	}
	var active int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'learned_fact' AND memory_state = 'active'`,
	).Scan(&active)
	if active != 0 {
		t.Fatalf("active learned_fact rows = %d, want 0", active)
	}
}

func TestPhaseEpisodeDistillation_PromotesRepeatedLearnings(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:      "ship release",
			Outcome:   "success",
			Learnings: []string{"guard-triggered revision required before final answer"},
		})
	}

	pipeline := &ConsolidationPipeline{}
	promoted := pipeline.phaseEpisodeDistillation(ctx, store)
	if promoted == 0 {
		t.Fatalf("expected at least one distilled fact, got 0")
	}

	var count int
	var value string
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(value), '') FROM semantic_memory WHERE category = 'episode_learning'`,
	).Scan(&count, &value)
	if count != 1 {
		t.Fatalf("expected one episode_learning row, got %d", count)
	}
	if value != "guard-triggered revision required before final answer" {
		t.Fatalf("unexpected episode_learning value %q", value)
	}
}

func TestPhaseEpisodeDistillation_IgnoresLowSupport(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Only two episodes — below MinDistillSupport for evidence.
	for i := 0; i < 2; i++ {
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:         "investigate outage",
			Outcome:      "success",
			EvidenceRefs: []string{"anecdote-only evidence"},
		})
	}

	pipeline := &ConsolidationPipeline{}
	pipeline.phaseEpisodeDistillation(ctx, store)

	var count int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE category = 'learned_fact'`,
	).Scan(&count)
	if count != 0 {
		t.Fatalf("expected no learned_fact rows below support threshold, got %d", count)
	}
}

func TestPhaseEpisodeDistillation_IgnoresLowQualityEpisodes(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Three episodes that all hit "failure" outcome — distillation must skip.
	for i := 0; i < 3; i++ {
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:         "bad run",
			Outcome:      "failure",
			EvidenceRefs: []string{"bad evidence"},
		})
	}

	pipeline := &ConsolidationPipeline{}
	pipeline.phaseEpisodeDistillation(ctx, store)

	var count int
	_ = store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM semantic_memory WHERE category IN ('fix_pattern', 'learned_fact')`,
	).Scan(&count)
	if count != 0 {
		t.Fatalf("expected failure-outcome episodes to be skipped, got %d rows", count)
	}
}

func TestPhaseEpisodeDistillation_PinsAcceptedPromotionBreadth(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Three high-quality episodes repeating the learning/evidence/relation
	// signals, and two repeating the fix pattern. This should promote exactly
	// the accepted breadth:
	//   - episode_learning (support >= 3)
	//   - fix_pattern      (support >= 2)
	//   - one canonical knowledge_fact relation (support >= 3)
	for i := 0; i < 3; i++ {
		summary := &EpisodeSummary{
			Goal:         "release orchestration",
			Outcome:      "success",
			Learnings:    []string{"verify rollout state before summarizing deployment health"},
			EvidenceRefs: []string{"deployment health came from rollout controller status"},
			Relations: []EpisodeRelation{
				{Subject: "rollout controller", Relation: "depends_on", Object: "deployment health"},
			},
			ResultQuality: 0.92,
		}
		if i < 2 {
			summary.FixPatterns = []string{"retry rollout-status read after controller warmup"}
		}
		writeEpisodeSummary(t, store, summary)
	}

	// Noise episodes that repeat some strings but are low quality must not widen
	// the promotion surface or create extra promoted rows. Evidence refs promote nothing (F3).
	for i := 0; i < 3; i++ {
		writeEpisodeSummary(t, store, &EpisodeSummary{
			Goal:         "bad release run",
			Outcome:      "failure",
			Learnings:    []string{"verify rollout state before summarizing deployment health"},
			EvidenceRefs: []string{"deployment health came from rollout controller status"},
			FixPatterns:  []string{"retry rollout-status read after controller warmup"},
			Relations: []EpisodeRelation{
				{Subject: "rollout controller", Relation: "depends_on", Object: "deployment health"},
			},
			ResultQuality: 0.25,
		})
	}

	pipeline := &ConsolidationPipeline{}
	promoted := pipeline.phaseEpisodeDistillation(ctx, store)
	if promoted != 3 {
		t.Fatalf("expected exactly 3 promoted artifacts, got %d", promoted)
	}

	var episodeLearning, learnedFact, fixPattern int
	if err := store.QueryRowContext(ctx,
		`SELECT
			SUM(CASE WHEN category = 'episode_learning' THEN 1 ELSE 0 END),
			SUM(CASE WHEN category = 'learned_fact' THEN 1 ELSE 0 END),
			SUM(CASE WHEN category = 'fix_pattern' THEN 1 ELSE 0 END)
		   FROM semantic_memory`,
	).Scan(&episodeLearning, &learnedFact, &fixPattern); err != nil {
		t.Fatalf("query semantic_memory breadth: %v", err)
	}
	if episodeLearning != 1 || learnedFact != 0 || fixPattern != 1 {
		t.Fatalf("unexpected semantic breadth: episode_learning=%d learned_fact=%d fix_pattern=%d",
			episodeLearning, learnedFact, fixPattern)
	}

	var facts int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM knowledge_facts WHERE relation = 'depends_on'`,
	).Scan(&facts); err != nil {
		t.Fatalf("query distilled relations: %v", err)
	}
	if facts != 1 {
		t.Fatalf("expected exactly 1 distilled canonical relation, got %d", facts)
	}
}
