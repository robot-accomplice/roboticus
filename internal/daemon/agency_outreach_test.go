package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/testutil"
)

func outreachFixture(t *testing.T) (*db.Store, *fakeRouter, outreachSender, string) {
	t.Helper()
	store := testutil.TempStore(t)
	id := db.NewID()
	if _, err := db.NewInspirationRepository(store).InsertIdea(context.Background(), db.InspirationIdeaRow{
		ID: id, Title: "Book a taxi", Rationale: "Flight Sunday", NextStep: "Book for 11:30",
		EvidenceRefs: []string{"semantic_memory:a"}, DedupHash: "h-" + id,
	}); err != nil {
		t.Fatal(err)
	}
	r := newFakeRouter("telegram")
	return store, r, outreachSender{
		router: r, operatorIDs: []string{"telegram:42"},
		outreach: db.NewAgencyOutreachRepository(store), ideas: db.NewAgencyBoundsRepository(store),
	}, id
}

func outreachOn() core.AgencyConfig {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled, cfg.Outreach.Enabled = true, true
	return cfg
}

// A proposal inside the bounds reaches the operator once, and the send is recorded so the
// next cycle does not send it again.
func TestOutreachSender_SendsOnceAndRecords(t *testing.T) {
	_, r, o, id := outreachFixture(t)
	ctx := context.Background()
	now := time.Now()
	for i := 0; i < 2; i++ {
		if err := o.send(ctx, outreachOn(), id, now.Add(time.Duration(i)*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.sent) != 1 || r.sent[0].RecipientID != "42" {
		t.Fatalf("sent = %+v, want one message to the operator", r.sent)
	}
	if !strings.Contains(rawNoticeText(t, r.sent[0]), "/accept "+id[:8]) {
		t.Fatalf("message lacks the short accept id: %s", rawNoticeText(t, r.sent[0]))
	}
	n, _, err := o.outreach.SentSince(ctx, now.Add(-time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("recorded sends = %d err=%v, want 1", n, err)
	}
}

// A held message is recorded with its reason, and nothing goes out.
func TestOutreachSender_HeldIsRecordedWithReason(t *testing.T) {
	store, r, o, id := outreachFixture(t)
	cfg := outreachOn()
	cfg.Paused = true
	if err := o.send(context.Background(), cfg, id, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(r.sent) != 0 {
		t.Fatalf("a paused agent sent %d messages", len(r.sent))
	}
	var status, reason string
	if err := store.QueryRowContext(context.Background(), `SELECT status, reason FROM agency_outreach WHERE idea_id = ?`, id).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != db.OutreachHeld || !strings.Contains(reason, "paused") {
		t.Fatalf("recorded %s / %q, want held / paused", status, reason)
	}
}

// agency.outreach.platforms limits the channels; an operator on another platform gets nothing.
func TestOutreachSender_OnlyAllowedPlatforms(t *testing.T) {
	_, r, o, id := outreachFixture(t)
	cfg := outreachOn()
	cfg.Outreach.Platforms = []string{"discord"}
	_ = o.send(context.Background(), cfg, id, time.Now())
	if len(r.sent) != 0 {
		t.Fatalf("sent to a platform outside agency.outreach.platforms: %+v", r.sent)
	}
}

// Pending conversational agency-rule proposals must be delivered through the same outreach
// bounds and deduplicated so each pending proposal is sent to the operator once.
func TestOutreachSender_RuleProposalsSentOnceAndRespectBounds(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ruleRepo := db.NewAgencyRuleProposalsRepository(store)
	id := "ruleprop12345678"
	if _, err := ruleRepo.InsertProposal(ctx, db.AgencyRuleProposal{
		ID:          id,
		MessageID:   "msg-1",
		SessionID:   "s1",
		Quote:       "Always ask before sending external emails",
		ScenarioID:  "booking_cancelled",
		ActionClass: "external_email",
		Posture:     "confirm",
		Rationale:   "Explicit standing instruction from operator.",
	}); err != nil {
		t.Fatal(err)
	}
	r := newFakeRouter("telegram")
	o := outreachSender{
		router:      r,
		operatorIDs: []string{"telegram:42"},
		outreach:    db.NewAgencyOutreachRepository(store),
		ideas:       db.NewAgencyBoundsRepository(store),
		rules:       ruleRepo,
	}
	now := time.Now()
	cfg := outreachOn()
	o.sendPendingRuleProposals(ctx, cfg, now)
	o.sendPendingRuleProposals(ctx, cfg, now.Add(24*time.Hour))
	if len(r.sent) != 1 || r.sent[0].RecipientID != "42" {
		t.Fatalf("sent = %+v, want exactly one delivery", r.sent)
	}
	body := rawNoticeText(t, r.sent[0])
	if !strings.Contains(body, "/confirm-rule ruleprop") || !strings.Contains(body, "external_email -> confirm") {
		t.Fatalf("unexpected rule proposal outreach body: %s", body)
	}
}
