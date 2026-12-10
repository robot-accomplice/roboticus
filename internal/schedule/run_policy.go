package schedule

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrQuietRun is returned by an executor when a silent run ends with nothing to report. The worker
// records the run as quiet and treats it as a success.
var ErrQuietRun = errors.New("schedule: quiet run, nothing to report")

// ErrJobStopped is returned by an executor when the job was disabled or deleted while it ran, so
// its result was not delivered. The worker records the run as stopped. It is not a failure: a
// retry would run the job the user has just stopped.
var ErrJobStopped = errors.New("schedule: job disabled or deleted during the run; result not delivered")

// QuietReply is the exact reply a silent run's agent gives when nothing needs attention.
const QuietReply = "QUIET_RUN"

// IsQuietOutcome reports whether a silent run's output has nothing for the principal: it is empty
// or exactly QuietReply. Any other text is a finding and must be delivered.
func IsQuietOutcome(content string) bool {
	c := strings.TrimSpace(content)
	return c == "" || c == QuietReply
}

// ActiveHours is a daily window [start, end) in a time zone. start > end wraps midnight.
type ActiveHours struct {
	loc        *time.Location
	start, end int // minutes after midnight
	raw        string
}

// ParseActiveHours parses "[TZ=Zone ]HH:MM-HH:MM". The empty string means no window (nil, nil).
// A zone that does not load, or a malformed range, is an error.
func ParseActiveHours(s string) (*ActiveHours, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	loc, rest := time.UTC, s
	if strings.HasPrefix(s, "TZ=") || strings.HasPrefix(s, "CRON_TZ=") {
		l, r := parseTZPrefix(s)
		if l == nil {
			return nil, fmt.Errorf("active_hours %q: unknown time zone", s)
		}
		loc, rest = l, r
	}
	from, to, ok := strings.Cut(strings.TrimSpace(rest), "-")
	if !ok {
		return nil, fmt.Errorf("active_hours %q: want HH:MM-HH:MM", s)
	}
	start, err := parseClock(from)
	if err != nil {
		return nil, fmt.Errorf("active_hours %q: %w", s, err)
	}
	end, err := parseClock(to)
	if err != nil {
		return nil, fmt.Errorf("active_hours %q: %w", s, err)
	}
	if start == end {
		return nil, fmt.Errorf("active_hours %q: start equals end", s)
	}
	return &ActiveHours{loc: loc, start: start, end: end, raw: s}, nil
}

func parseClock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("bad time %q, want HH:MM", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// Contains reports whether t falls inside the window, read in the window's time zone.
func (a *ActiveHours) Contains(t time.Time) bool {
	l := t.In(a.loc)
	m := l.Hour()*60 + l.Minute()
	if a.start < a.end {
		return m >= a.start && m < a.end
	}
	return m >= a.start || m < a.end
}

// NextOpen returns the first window start at or after t.
func (a *ActiveHours) NextOpen(t time.Time) time.Time {
	l := t.In(a.loc)
	open := time.Date(l.Year(), l.Month(), l.Day(), a.start/60, a.start%60, 0, 0, a.loc)
	if open.Before(l) {
		open = open.AddDate(0, 0, 1)
	}
	return open
}

// policyDecision is the run policy's verdict for one due run. An empty status means run it.
type policyDecision struct {
	status     CronRunStatus
	reason     string
	deferUntil *time.Time
}

// decideRunPolicy applies the late window first, then active hours. A run too late to be useful is
// skipped even inside active hours; a run in time but outside active hours waits for the opening.
func decideRunPolicy(job *CronJob, now time.Time) policyDecision {
	if job.LateWindowMs > 0 {
		if scheduled, ok := scheduledTime(job); ok {
			window := time.Duration(job.LateWindowMs) * time.Millisecond
			if late := now.Sub(scheduled); late > window {
				return policyDecision{
					status: CronRunSkippedMissed,
					reason: fmt.Sprintf("late_window: scheduled %s, %s late, window %s",
						scheduled.UTC().Format(time.RFC3339), late.Round(time.Second), window),
				}
			}
		}
	}
	if job.ActiveHours != "" {
		ah, err := ParseActiveHours(job.ActiveHours)
		if err != nil {
			return policyDecision{status: CronRunDeferredInactive,
				reason: fmt.Sprintf("active_hours: invalid window %q, run blocked: %v", job.ActiveHours, err)}
		}
		if ah != nil && !ah.Contains(now) {
			open := ah.NextOpen(now)
			return policyDecision{status: CronRunDeferredInactive, deferUntil: &open,
				reason: fmt.Sprintf("active_hours: outside %s, deferred to %s", ah.raw, open.UTC().Format(time.RFC3339))}
		}
	}
	return policyDecision{}
}

// scheduledTime is when the due run was meant to start. A cron job without next_run_at fires only
// inside its slot, so it is never late.
func scheduledTime(job *CronJob) (time.Time, bool) {
	if job.NextRunAt != nil {
		return *job.NextRunAt, true
	}
	switch job.Kind {
	case ScheduleInterval:
		if job.LastRunAt != nil && job.IntervalMs > 0 {
			return job.LastRunAt.Add(time.Duration(job.IntervalMs) * time.Millisecond), true
		}
	case ScheduleAt:
		if t, err := time.Parse(time.RFC3339, job.Expression); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
