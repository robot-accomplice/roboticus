package agency

import (
	"fmt"
	"strings"
	"time"

	"kopos/internal/core"
	"kopos/internal/textutil"
)

// OutreachState is what the store knows about past unasked messages.
type OutreachState struct {
	SentToday   int
	LastSent    time.Time
	AlreadySent bool
}

// OutreachIDLength is how many leading characters of an idea id the message shows and the
// /accept and /reject commands take: short enough to type on a phone.
const OutreachIDLength = 8

// OutreachDecision says whether one unasked message may go now, and why not.
func OutreachDecision(cfg core.AgencyConfig, now time.Time, st OutreachState) (bool, string) {
	switch {
	case !cfg.Enabled || !cfg.Outreach.Enabled:
		return false, "agency.outreach is off"
	case cfg.Paused:
		return false, "agency is paused"
	case st.AlreadySent:
		return false, "this idea was already sent"
	}
	quiet, err := core.ParseQuietHours(cfg.QuietHoursStart, cfg.QuietHoursEnd)
	if err != nil {
		return false, "quiet hours are not valid: " + err.Error()
	}
	if quiet.Contains(now) {
		return false, "quiet hours"
	}
	if st.SentToday >= cfg.Outreach.MaxPerDay {
		return false, fmt.Sprintf("daily cap of %d reached", cfg.Outreach.MaxPerDay)
	}
	if !st.LastSent.IsZero() && now.Sub(st.LastSent) < time.Duration(cfg.Outreach.MinIntervalMinutes)*time.Minute {
		return false, fmt.Sprintf("less than %d minutes since the last message", cfg.Outreach.MinIntervalMinutes)
	}
	return true, ""
}

// StartOfLocalDay is the start of the calendar day of now, in now's location.
func StartOfLocalDay(now time.Time) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
}

// OutreachMessage is the plain-English deterministic fallback text for one unasked proposal:
// the idea, why it came up, the suggested next step, how much memory supports it, and an
// invitation to reply in plain English (no slash commands or raw IDs).
func OutreachMessage(idea core.AgencyInspirationRow) string {
	var b strings.Builder
	title := strings.TrimSpace(idea.Title)
	rationale := strings.TrimSpace(idea.Rationale)
	nextStep := strings.TrimSpace(idea.NextStep)
	if title != "" {
		fmt.Fprintf(&b, "I had an idea: %s.", title)
	}
	if rationale != "" {
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		b.WriteString(rationale)
		if !strings.HasSuffix(rationale, ".") && !strings.HasSuffix(rationale, "!") && !strings.HasSuffix(rationale, "?") {
			b.WriteString(".")
		}
	}
	if nextStep != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "Next step: %s", nextStep)
	}
	if len(idea.EvidenceRefs) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		noun := "notes"
		if len(idea.EvidenceRefs) == 1 {
			noun = "note"
		}
		fmt.Fprintf(&b, "Based on %d %s from memory.", len(idea.EvidenceRefs), noun)
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	b.WriteString("Let me know in plain English if you want me to go ahead or skip it.")
	return b.String()
}

// ShortIdeaID is the leading part of an idea id that commands accept.
func ShortIdeaID(id string) string {
	return textutil.TruncateBytes(id, OutreachIDLength)
}

// RuleProposalMessage formats a plain-English deterministic fallback for a conversational
// standing-rule proposal, using human-readable scenario titles and option labels with zero
// raw enum names, hex IDs, or slash commands.
func RuleProposalMessage(_ string, quote, actionClass, posture, rationale string) string {
	scenarioLabel := strings.ReplaceAll(strings.TrimSpace(actionClass), "_", " ")
	postureLabel := HumanizePosture(posture)
	if sc, ok := ScenarioByActionClass(actionClass); ok {
		scenarioLabel = sc.Title
		postureLabel = OptionLabel(sc, posture)
	}
	var b strings.Builder
	if q := strings.TrimSpace(quote); q != "" {
		fmt.Fprintf(&b, "Earlier you mentioned %q.\n", q)
	}
	fmt.Fprintf(&b, "Would you like me to save a standing rule for %s: %s?", scenarioLabel, postureLabel)
	if r := strings.TrimSpace(rationale); r != "" {
		fmt.Fprintf(&b, "\n%s", r)
	}
	b.WriteString("\nJust reply in plain English to confirm or skip this rule.")
	return b.String()
}
