package schedule

import (
	"strings"
	"testing"
	"time"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// The window is the principal's day. A check at 07:59 must not run, a check at 08:00 must, and a
// check at 18:00 must not: the end is exclusive so "08:00-18:00" means ten hours, not ten and a bit.
func TestActiveHours_ContainsUsesTheWindowTimeZone(t *testing.T) {
	ah, err := ParseActiveHours("TZ=Asia/Dubai 08:00-18:00")
	if err != nil {
		t.Fatal(err)
	}
	dubai := mustLoc(t, "Asia/Dubai")
	cases := []struct {
		at   time.Time
		want bool
	}{
		{time.Date(2026, 11, 16, 7, 59, 0, 0, dubai), false},
		{time.Date(2026, 11, 16, 8, 0, 0, 0, dubai), true},
		{time.Date(2026, 11, 16, 17, 59, 0, 0, dubai), true},
		{time.Date(2026, 11, 16, 18, 0, 0, 0, dubai), false},
		// 05:00 UTC is 09:00 in Dubai. A window read in UTC would wrongly call this closed.
		{time.Date(2026, 11, 16, 5, 0, 0, 0, time.UTC), true},
	}
	for _, c := range cases {
		if got := ah.Contains(c.at); got != c.want {
			t.Errorf("Contains(%s) = %v, want %v", c.at.Format(time.RFC3339), got, c.want)
		}
	}
}

// An on-call principal can want checks overnight only. A window whose start is after its end
// wraps midnight; reading it as an empty window would silence every check.
func TestActiveHours_OvernightWindowWrapsMidnight(t *testing.T) {
	ah, err := ParseActiveHours("TZ=UTC 22:00-06:00")
	if err != nil {
		t.Fatal(err)
	}
	for at, want := range map[string]bool{
		"2026-11-16T23:30:00Z": true,
		"2026-11-17T05:59:00Z": true,
		"2026-11-17T06:00:00Z": false,
		"2026-11-16T12:00:00Z": false,
	} {
		ts, _ := time.Parse(time.RFC3339, at)
		if got := ah.Contains(ts); got != want {
			t.Errorf("Contains(%s) = %v, want %v", at, got, want)
		}
	}
}

// A deferred job must wake at the next opening, not one interval later and not at midnight.
func TestActiveHours_NextOpen(t *testing.T) {
	ah, err := ParseActiveHours("TZ=UTC 08:00-18:00")
	if err != nil {
		t.Fatal(err)
	}
	evening := time.Date(2026, 11, 16, 20, 0, 0, 0, time.UTC)
	if got, want := ah.NextOpen(evening), time.Date(2026, 11, 17, 8, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("NextOpen(evening) = %s, want %s", got, want)
	}
	early := time.Date(2026, 11, 16, 6, 0, 0, 0, time.UTC)
	if got, want := ah.NextOpen(early), time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("NextOpen(early) = %s, want %s", got, want)
	}
}

// A typo in the window must fail at create time. Silently treating it as "always open" would send
// messages at 03:00; treating it as "never open" would silence the EA with no sign of why.
func TestParseActiveHours_RejectsMalformedWindows(t *testing.T) {
	for _, bad := range []string{"8-18", "08:00", "25:00-26:00", "08:00-08:00", "TZ=Mars/Base 08:00-18:00", "08:60-09:00"} {
		if _, err := ParseActiveHours(bad); err == nil {
			t.Errorf("ParseActiveHours(%q) accepted a malformed window", bad)
		}
	}
	if ah, err := ParseActiveHours(""); err != nil || ah != nil {
		t.Errorf("empty window must mean no restriction, got %v, %v", ah, err)
	}
}

// EA-R20: a daily briefing scheduled for 08:00 must not arrive at 15:00 because the daemon was
// down. With a 30-minute late window the run is skipped, and the reason names the policy, the
// scheduled time, and how late it was, so an operator can tell a skip from a lost job.
func TestDecideRunPolicy_SkipsRunMissedBeyondLateWindow(t *testing.T) {
	scheduled := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	job := &CronJob{Kind: ScheduleCron, Expression: "0 8 * * *", NextRunAt: &scheduled, LateWindowMs: (30 * time.Minute).Milliseconds()}
	now := time.Date(2026, 11, 16, 15, 0, 0, 0, time.UTC)

	d := decideRunPolicy(job, now)
	if d.status != CronRunSkippedMissed {
		t.Fatalf("status = %q, want %q", d.status, CronRunSkippedMissed)
	}
	for _, want := range []string{"late_window", "2026-11-16T08:00:00Z", "7h0m0s", "30m0s"} {
		if !strings.Contains(d.reason, want) {
			t.Errorf("reason %q does not name %q", d.reason, want)
		}
	}
}

// The window is a tolerance, not a ban: a restart at 08:10 must still send the 08:00 briefing.
func TestDecideRunPolicy_RunsLateRunInsideLateWindow(t *testing.T) {
	scheduled := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	job := &CronJob{Kind: ScheduleCron, Expression: "0 8 * * *", NextRunAt: &scheduled, LateWindowMs: (30 * time.Minute).Milliseconds()}
	if d := decideRunPolicy(job, scheduled.Add(10*time.Minute)); d.status != "" {
		t.Fatalf("a run 10m late inside a 30m window was blocked: %q (%s)", d.status, d.reason)
	}
}

// A job with no late window keeps today's behaviour: it catches up once after a restart. Every job
// that existed before KOP-297 must run exactly as it did.
func TestDecideRunPolicy_NoLateWindowKeepsCatchUp(t *testing.T) {
	scheduled := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	job := &CronJob{Kind: ScheduleCron, Expression: "0 8 * * *", NextRunAt: &scheduled}
	if d := decideRunPolicy(job, scheduled.Add(7*time.Hour)); d.status != "" {
		t.Fatalf("a job with no late window was blocked: %q", d.status)
	}
}

// An interval check that has not run since yesterday is late by the gap, measured from when it
// was due (last run + interval), not from the last run.
func TestDecideRunPolicy_IntervalLatenessCountsFromDueTime(t *testing.T) {
	last := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	job := &CronJob{Kind: ScheduleInterval, IntervalMs: (15 * time.Minute).Milliseconds(), LastRunAt: &last, LateWindowMs: (10 * time.Minute).Milliseconds()}
	if d := decideRunPolicy(job, last.Add(20*time.Minute)); d.status != "" {
		t.Fatalf("5m late inside a 10m window was blocked: %q", d.status)
	}
	if d := decideRunPolicy(job, last.Add(30*time.Minute)); d.status != CronRunSkippedMissed {
		t.Fatalf("15m late beyond a 10m window was not skipped: %q", d.status)
	}
}

// EA-R22 / section 5.1: inbox checks run only inside active hours. Outside them the run is
// deferred to the next opening, and the decision says so.
func TestDecideRunPolicy_DefersOutsideActiveHours(t *testing.T) {
	job := &CronJob{Kind: ScheduleInterval, IntervalMs: (15 * time.Minute).Milliseconds(), ActiveHours: "TZ=UTC 08:00-18:00"}
	now := time.Date(2026, 11, 16, 23, 0, 0, 0, time.UTC)

	d := decideRunPolicy(job, now)
	if d.status != CronRunDeferredInactive {
		t.Fatalf("status = %q, want %q", d.status, CronRunDeferredInactive)
	}
	if want := time.Date(2026, 11, 17, 8, 0, 0, 0, time.UTC); d.deferUntil == nil || !d.deferUntil.Equal(want) {
		t.Fatalf("deferUntil = %v, want %s", d.deferUntil, want)
	}
	if !strings.Contains(d.reason, "active_hours") || !strings.Contains(d.reason, "08:00-18:00") {
		t.Errorf("reason %q does not name the policy and window", d.reason)
	}
}

// A malformed window that reached the database (written before validation, or edited by hand) must
// fail closed: the job does not run, and the reason says why.
func TestDecideRunPolicy_MalformedActiveHoursFailsClosed(t *testing.T) {
	job := &CronJob{Kind: ScheduleInterval, IntervalMs: 1000, ActiveHours: "nine to five"}
	d := decideRunPolicy(job, time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC))
	if d.status != CronRunDeferredInactive || !strings.Contains(d.reason, "nine to five") {
		t.Fatalf("malformed window did not fail closed: %q (%s)", d.status, d.reason)
	}
}

// A silent run ends quiet when the agent says there is nothing to report, or says nothing.
// Any other text is a finding and must reach the principal.
func TestIsQuietOutcome(t *testing.T) {
	for content, want := range map[string]bool{
		"":                                    true,
		"   \n":                               true,
		QuietReply:                            true,
		"  " + QuietReply + "\n":              true,
		"New mail from the board.":            false,
		QuietReply + " but also a new invite": false,
	} {
		if got := IsQuietOutcome(content); got != want {
			t.Errorf("IsQuietOutcome(%q) = %v, want %v", content, got, want)
		}
	}
}
