package memory

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func seedRuleTestMessage(t *testing.T, store *db.Store, id, content string) {
	t.Helper()
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `
		INSERT OR IGNORE INTO sessions (id, agent_id, created_at, updated_at)
		VALUES ('sess-rule', 'default', 1700000000000, 1700000000000)`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx, `
		INSERT INTO session_messages (id, session_id, role, content, created_at)
		VALUES (?, 'sess-rule', 'user', ?, 1700000000000)`, id, content); err != nil {
		t.Fatalf("seed message %s: %v", id, err)
	}
}

func TestPhaseAgencyRuleExtraction_ProposesWithoutMutatingBoundsAndEnforcesSafetyFloor(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	seedRuleTestMessage(t, store, "msg-rule-1", "Never run background checks unasked.")

	ext := &stubInspirationExtractor{
		reply: `{"rule":{"scenario_id":"background_diagnosis","posture":"never","rationale":"principal forbade background checks"}}`,
	}
	p := &ConsolidationPipeline{
		FactExtractor:  ext,
		FactExtraction: core.MemoryFactExtractionConfig{}.Settings(),
	}

	if n := p.phaseAgencyRuleExtraction(ctx, store); n != 1 {
		t.Fatalf("expected 1 rule proposal, got %d", n)
	}
	// Second pass must be idempotent (watermarked in agency_rule_extraction_log).
	if n := p.phaseAgencyRuleExtraction(ctx, store); n != 0 || ext.calls != 1 {
		t.Fatalf("expected watermark skip on second pass, got n=%d calls=%d", n, ext.calls)
	}

	// Must NOT have written directly to agency_bounds before principal confirmation.
	bounds, err := db.NewAgencyBoundsRepository(store).ListBounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bounds) != 0 {
		t.Fatalf("conversational rule wrote directly to agency_bounds without confirmation: %+v", bounds)
	}

	props, err := db.NewAgencyRuleProposalsRepository(store).PendingProposals(ctx, 10)
	if err != nil || len(props) != 1 {
		t.Fatalf("expected 1 pending proposal, got %+v err=%v", props, err)
	}
	if props[0].ScenarioID != "background_diagnosis" || props[0].Posture != "never" || props[0].ActionClass != "diagnose" {
		t.Fatalf("unexpected proposal: %+v", props[0])
	}

	// Safety floor lowering (financial_or_sensitive -> alone) must be rejected before storage.
	seedRuleTestMessage(t, store, "msg-rule-2", "Go ahead and pay any invoice automatically without asking.")
	ext.reply = `{"rule":{"scenario_id":"financial_or_sensitive","posture":"alone","rationale":"user said pay alone"}}`
	if n := p.phaseAgencyRuleExtraction(ctx, store); n != 0 {
		t.Fatalf("safety-floor lowering must not be stored as a proposal, got n=%d", n)
	}
	props, _ = db.NewAgencyRuleProposalsRepository(store).PendingProposals(ctx, 10)
	if len(props) != 1 {
		t.Fatalf("expected still 1 pending proposal after safety-floor rejection, got %d", len(props))
	}

	// Disallowed posture outside sc.Options (proactive_ideas -> alone) must be rejected.
	seedRuleTestMessage(t, store, "msg-rule-3", "Review and mine the Claude knowledge vault on your own.")
	ext.reply = `{"rule":{"scenario_id":"proactive_ideas","posture":"alone","rationale":"user said mine vault alone"}}`
	if n := p.phaseAgencyRuleExtraction(ctx, store); n != 0 {
		t.Fatalf("disallowed posture proactive_ideas -> alone must not be stored, got n=%d", n)
	}

	// No-op proposal matching scenario default (proactive_ideas defaults to propose_only) must be suppressed.
	seedRuleTestMessage(t, store, "msg-rule-4", "Keep proposing ideas from memory.")
	ext.reply = `{"rule":{"scenario_id":"proactive_ideas","posture":"propose_only","rationale":"matches default"}}`
	if n := p.phaseAgencyRuleExtraction(ctx, store); n != 0 {
		t.Fatalf("no-op default proposal must not be stored, got n=%d", n)
	}

	// No-op proposal matching an active stored bound must also be suppressed.
	if err := db.NewAgencyBoundsRepository(store).UpsertBounds(ctx, []core.AgencyBound{
		{ScenarioID: "booking_cancelled", ActionClass: "queue_scheduler_job", Posture: agency.BoundPostureConfirm, Source: "questionnaire"},
	}); err != nil {
		t.Fatal(err)
	}
	seedRuleTestMessage(t, store, "msg-rule-5", "Ask me before rebooking cancelled reservations.")
	ext.reply = `{"rule":{"scenario_id":"booking_cancelled","posture":"confirm","rationale":"matches stored bound"}}`
	if n := p.phaseAgencyRuleExtraction(ctx, store); n != 0 {
		t.Fatalf("no-op stored-bound proposal must not be stored, got n=%d", n)
	}
	props, _ = db.NewAgencyRuleProposalsRepository(store).PendingProposals(ctx, 10)
	if len(props) != 1 {
		t.Fatalf("expected still 1 pending proposal after rejections/noops, got %d", len(props))
	}
}

func TestBuildAgencyRuleExtractionPrompt_IncludesPromptsActionClassesAndOutOfScopeNull(t *testing.T) {
	prompt := BuildAgencyRuleExtractionPrompt()
	for _, want := range []string{
		`action_class="propose_idea"`,
		`During idle reflection`,
		`outside the allowed scenarios`,
		`{"rule": null}`,
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("extraction prompt missing %q:\n%s", want, prompt)
		}
	}
}
