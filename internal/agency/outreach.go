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

// OutreachMessage is the text of one unasked proposal: the idea, why, the next step, how much
// evidence it cites, and the one-step way to accept or reject it.
func OutreachMessage(idea core.AgencyInspirationRow) string {
	short := ShortIdeaID(idea.ID)
	var b strings.Builder
	fmt.Fprintf(&b, "Idea: %s\n", strings.TrimSpace(idea.Title))
	fmt.Fprintf(&b, "Why: %s\n", strings.TrimSpace(idea.Rationale))
	fmt.Fprintf(&b, "Next step: %s\n", strings.TrimSpace(idea.NextStep))
	fmt.Fprintf(&b, "Based on %d item(s) from memory.\n", len(idea.EvidenceRefs))
	fmt.Fprintf(&b, "Reply in plain English (yes/accept or no/reject, reason optional) or /accept %s / /reject %s.", short, short)
	return b.String()
}

// ShortIdeaID is the leading part of an idea id that messages show.
func ShortIdeaID(id string) string {
	return textutil.TruncateBytes(id, OutreachIDLength)
}
