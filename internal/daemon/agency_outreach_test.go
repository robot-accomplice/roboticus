package daemon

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
	body := rawNoticeText(t, r.sent[0])
	if !strings.Contains(body, "Book a taxi") || strings.Contains(body, "/accept") || strings.Contains(body, id[:8]) {
		t.Fatalf("message should be plain English with no slash command or hex id: %s", body)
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
	if !strings.Contains(body, "Always ask before sending external emails") ||
		!strings.Contains(body, "plain English") ||
		strings.Contains(body, "/confirm-rule") ||
		strings.Contains(body, "external_email -> confirm") {
		t.Fatalf("unexpected rule proposal outreach body: %s", body)
	}
}

type fakeVoiceLLM struct {
	reply string
	err   error
	calls int
	last  *llm.Request
}

func (f *fakeVoiceLLM) Complete(_ context.Context, req *llm.Request) (*llm.Response, error) {
	f.calls++
	f.last = req
	if f.err != nil {
		return nil, f.err
	}
	return &llm.Response{Content: f.reply}, nil
}

// When an LLM is wired, outreach is drafted in the agent's persona voice and never leaks
// internal enums or slash commands; if the draft leaks internals, it falls back cleanly.
func TestOutreachSender_DraftsInAgentVoiceAndGuardsLeaks(t *testing.T) {
	_, r, o, id := outreachFixture(t)
	voice := &fakeVoiceLLM{reply: "Hey — I noticed your Sunday flight and thought I could book a taxi for 11:30. Want me to go ahead?"}
	o.voiceLLM = voice
	o.voiceModel = "test-model"
	o.agentName = "Duncan Idaho"
	o.personality = "Direct, loyal, concise."

	if err := o.send(context.Background(), outreachOn(), id, time.Now()); err != nil {
		t.Fatal(err)
	}
	if voice.calls != 1 {
		t.Fatalf("voice LLM calls = %d, want 1", voice.calls)
	}
	if !strings.Contains(voice.last.Messages[0].Content, "Duncan Idaho") || !strings.Contains(voice.last.Messages[0].Content, "Direct, loyal, concise.") {
		t.Fatalf("system prompt missing persona context: %s", voice.last.Messages[0].Content)
	}
	body := rawNoticeText(t, r.sent[0])
	if body != voice.reply {
		t.Fatalf("sent body = %q, want voice draft %q", body, voice.reply)
	}

	// If the model leaks a slash command or internal enum, fall back to plain-English deterministic text.
	leakingVoice := &fakeVoiceLLM{reply: "Reply /confirm-rule abc12345 to set propose_idea -> alone."}
	o.voiceLLM = leakingVoice
	fallback := "Plain English fallback."
	got := o.draftInVoice(context.Background(), "standing rule proposal", "facts", fallback)
	if got != fallback {
		t.Fatalf("leaking voice draft was not replaced by fallback: %q", got)
	}
}

// A pending rule proposal whose posture already matches the scenario's active/default posture
// is a no-op and must not be sent.
func TestOutreachSender_SuppressesNoOpRuleProposal(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ruleRepo := db.NewAgencyRuleProposalsRepository(store)
	if _, err := ruleRepo.InsertProposal(ctx, db.AgencyRuleProposal{
		ID:          "noopprop12345678",
		MessageID:   "msg-noop",
		SessionID:   "s1",
		Quote:       "Propose ideas from memory",
		ScenarioID:  "proactive_ideas",
		ActionClass: "propose_idea",
		Posture:     "propose_only",
		Rationale:   "Already the default",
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
	o.sendPendingRuleProposals(ctx, outreachOn(), time.Now())
	if len(r.sent) != 0 {
		t.Fatalf("no-op rule proposal must not be sent, got %+v", r.sent)
	}
}
