package agency

import (
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
)

func outreachCfg() core.AgencyConfig {
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.Outreach.Enabled = true
	cfg.QuietHoursStart, cfg.QuietHoursEnd = "22:00", "07:00"
	return cfg
}

// Each bound the principal sets must hold an unasked message back; a bound that lets one
// through is the agent messaging the principal against their stated wish.
func TestOutreachDecision_EachBoundHoldsTheMessage(t *testing.T) {
	day := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	cases := []struct {
		name string
		mut  func(*core.AgencyConfig)
		now  time.Time
		st   OutreachState
		want string
	}{
		{"outreach off", func(c *core.AgencyConfig) { c.Outreach.Enabled = false }, day, OutreachState{}, "off"},
		{"paused", func(c *core.AgencyConfig) { c.Paused = true }, day, OutreachState{}, "paused"},
		{"already sent", nil, day, OutreachState{AlreadySent: true}, "already"},
		{"quiet late evening", nil, day.Add(11 * time.Hour), OutreachState{}, "quiet"},
		{"quiet after midnight", nil, day.Add(-7 * time.Hour), OutreachState{}, "quiet"},
		{"daily cap", nil, day, OutreachState{SentToday: core.DefaultAgencyOutreachMaxPerDay}, "cap"},
		{"interval", nil, day, OutreachState{SentToday: 1, LastSent: day.Add(-time.Minute)}, "minutes"},
	}
	for _, tc := range cases {
		cfg := outreachCfg()
		if tc.mut != nil {
			tc.mut(&cfg)
		}
		ok, why := OutreachDecision(cfg, tc.now, tc.st)
		if ok || !strings.Contains(why, tc.want) {
			t.Errorf("%s: ok=%v why=%q, want held with %q", tc.name, ok, why, tc.want)
		}
	}
	if ok, why := OutreachDecision(outreachCfg(), day, OutreachState{SentToday: 1, LastSent: day.Add(-3 * time.Hour)}); !ok {
		t.Fatalf("inside every bound the message must go, held: %s", why)
	}
}

// The deterministic fallback message must carry the proposal and evidence in plain English
// with zero slash commands or hex IDs.
func TestOutreachMessage_CarriesProposalEvidenceAndPlainEnglishReply(t *testing.T) {
	msg := OutreachMessage(core.AgencyInspirationRow{
		ID: "0123456789abcdef", Title: "Book a taxi", Rationale: "Flight Sunday", NextStep: "Book for 11:30",
		EvidenceRefs: []string{"semantic_memory:a", "episodic_memory:b"},
	})
	for _, want := range []string{"Book a taxi", "Flight Sunday", "Book for 11:30", "2 notes", "plain English"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	for _, forbid := range []string{"/accept", "/reject", "01234567"} {
		if strings.Contains(msg, forbid) {
			t.Errorf("message must not expose %q:\n%s", forbid, msg)
		}
	}
}

func TestRuleProposalMessage_UsesHumanLabelsWithNoSlashCommandsOrRawEnums(t *testing.T) {
	msg := RuleProposalMessage(
		"abcdef1234567890",
		"Always check with me before rescheduling bookings",
		"queue_scheduler_job",
		"confirm",
		"Operator asked to confirm booking changes first.",
	)
	for _, want := range []string{
		"Always check with me before rescheduling bookings",
		"Cancelled reservation or meeting",
		"Propose a replacement and ask before booking",
		"Operator asked to confirm booking changes first.",
		"plain English",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("rule proposal message lacks %q:\n%s", want, msg)
		}
	}
	for _, forbid := range []string{"/confirm-rule", "/decline-rule", "abcdef12", "queue_scheduler_job", "-> confirm"} {
		if strings.Contains(msg, forbid) {
			t.Errorf("rule proposal message must not expose %q:\n%s", forbid, msg)
		}
	}
}

func TestGrantRequestMessage_UsesHumanLabelsWithNoSlashCommands(t *testing.T) {
	msg := GrantRequestMessage("abcdef1234567890", ClassAnswers{
		ActionClass: "diagnose",
		Confirmed:   9,
		Declined:    1,
	})
	for _, want := range []string{"9 of my last 10", "read-only status checks and summaries", "plain English"} {
		if !strings.Contains(msg, want) {
			t.Errorf("grant request message lacks %q:\n%s", want, msg)
		}
	}
	for _, forbid := range []string{"/grant", "/deny", "abcdef12", `"diagnose"`} {
		if strings.Contains(msg, forbid) {
			t.Errorf("grant request message must not expose %q:\n%s", forbid, msg)
		}
	}
}
