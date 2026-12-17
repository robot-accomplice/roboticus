package core

import (
	"fmt"
	"strings"
	"time"
)

// AgencyOutreachConfig sets when the agent may message the operator unasked with a proposal
// it generated (dreaming plan phase 3 item 3). The recipients are the operator routes
// (security.operator_sender_ids); agency.quiet_hours_start/end hold every message back.
type AgencyOutreachConfig struct {
	// Enabled lets the agent send its own proposals to the operator unasked. Off by default.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MaxPerDay is the most unasked messages in one local calendar day.
	MaxPerDay int `json:"max_per_day" toml:"max_per_day" mapstructure:"max_per_day"`
	// MinIntervalMinutes is the shortest time between two unasked messages.
	MinIntervalMinutes int `json:"min_interval_minutes" toml:"min_interval_minutes" mapstructure:"min_interval_minutes"`
	// Platforms limits the channels used (for example telegram). Empty = every operator route.
	Platforms []string `json:"platforms" toml:"platforms" mapstructure:"platforms"`
}

// Defaults of agency.outreach.
const (
	DefaultAgencyOutreachMaxPerDay          = 3
	DefaultAgencyOutreachMinIntervalMinutes = 120
)

// QuietHours is a daily local-time window, in minutes after midnight. End before start
// means the window crosses midnight.
type QuietHours struct {
	Start, End int
	Set        bool
}

// ParseQuietHours reads agency.quiet_hours_start and _end ("HH:MM"). Both empty = no quiet hours.
func ParseQuietHours(start, end string) (QuietHours, error) {
	start, end = strings.TrimSpace(start), strings.TrimSpace(end)
	if start == "" && end == "" {
		return QuietHours{}, nil
	}
	if start == "" || end == "" {
		return QuietHours{}, fmt.Errorf("agency.quiet_hours_start and quiet_hours_end must both be set or both be empty")
	}
	s, err := parseClock(start)
	if err != nil {
		return QuietHours{}, fmt.Errorf("agency.quiet_hours_start: %w", err)
	}
	e, err := parseClock(end)
	if err != nil {
		return QuietHours{}, fmt.Errorf("agency.quiet_hours_end: %w", err)
	}
	return QuietHours{Start: s, End: e, Set: s != e}, nil
}

func parseClock(v string) (int, error) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return 0, fmt.Errorf("want HH:MM, got %q", v)
	}
	return t.Hour()*60 + t.Minute(), nil
}

const minutesPerDay = 24 * 60

// Contains reports whether the local time of now falls inside the quiet window.
func (q QuietHours) Contains(now time.Time) bool {
	return q.containsMinute(now.Hour()*60 + now.Minute())
}

func (q QuietHours) containsMinute(m int) bool {
	if !q.Set {
		return false
	}
	if q.Start < q.End {
		return m >= q.Start && m < q.End
	}
	return m >= q.Start || m < q.End
}

// AgencyEarnedAutonomyConfig sets when the agent may ask to act alone in one action class
// (dreaming plan phase 3 item 6). The agent only asks; the principal's accept writes the grant.
type AgencyEarnedAutonomyConfig struct {
	// Enabled lets the agent ask for a grant. Off by default.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MinDecisions is how many confirm or decline answers in one class the agent needs before it asks.
	MinDecisions int `json:"min_decisions" toml:"min_decisions" mapstructure:"min_decisions"`
	// MinAcceptanceRate is the share of those answers that must be confirmations (0-1).
	MinAcceptanceRate float64 `json:"min_acceptance_rate" toml:"min_acceptance_rate" mapstructure:"min_acceptance_rate"`
	// WindowDays is how far back the answers count, and how long a refused request blocks a new one.
	WindowDays int `json:"window_days" toml:"window_days" mapstructure:"window_days"`
}

// Defaults of agency.earned_autonomy.
const (
	DefaultEarnedAutonomyMinDecisions      = 10
	DefaultEarnedAutonomyMinAcceptanceRate = 0.9
	DefaultEarnedAutonomyWindowDays        = 30
)
