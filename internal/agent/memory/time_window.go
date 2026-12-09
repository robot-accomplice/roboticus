package memory

import (
	"context"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// WHY. Record age is part of pertinence (docs/decisions/2026-12-09-memory-search.md): a question
// with time in it ("yesterday", "on Monday", "last month") must prefer records from that time,
// and the past must stay recallable. Without this, every age signal prefers the newest record,
// which is wrong for a question about the past. The window is parsed once per retrieval call,
// travels on the context, and replaces "newer is better" wherever age is scored. It is a sliding
// score, not a filter (principal, 2026-12-09): a record outside the window ranks lower the
// further it is from it, and is never removed for its age.

// TimeWindow is the period a question asks about, as record ages in days: a record is inside when
// NewestAgeDays <= age <= OldestAgeDays.
type TimeWindow struct {
	Phrase        string  `json:"phrase"`
	NewestAgeDays float64 `json:"newest_age_days"`
	OldestAgeDays float64 `json:"oldest_age_days"`
}

// timeMatchFloor is the lowest time-match factor, for a record far from the window. It is above
// zero so that a strong match from another time still reaches the band.
const timeMatchFloor = 0.5

// TimeMatch is the time-match factor of a record of this age: 1 inside the window, then halving
// toward timeMatchFloor with every window width (at least one day) of distance from it.
func (w TimeWindow) TimeMatch(ageDays float64) float64 {
	var dist float64
	switch {
	case ageDays < w.NewestAgeDays:
		dist = w.NewestAgeDays - ageDays
	case ageDays > w.OldestAgeDays:
		dist = ageDays - w.OldestAgeDays
	default:
		return 1
	}
	width := max(w.OldestAgeDays-w.NewestAgeDays, 1)
	return timeMatchFloor + (1-timeMatchFloor)*math.Pow(0.5, dist/width)
}

var (
	reDaysAgo  = regexp.MustCompile(`\b(\d+|one|two|three|four|five|six|seven)\s+(day|days|week|weeks)\s+ago\b`)
	reWeekday  = regexp.MustCompile(`\b(monday|tuesday|wednesday|thursday|friday|saturday|sunday)\b`)
	numberWord = map[string]int{"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7}
)

// ParseTimeWindow finds the period a question asks about, against now in now's location. It
// returns false when the question names no period.
func ParseTimeWindow(query string, now time.Time) (TimeWindow, bool) {
	q := strings.ToLower(query)
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()) }
	today := day(now)
	window := func(phrase string, from, to time.Time) (TimeWindow, bool) {
		to = minTime(to, now)
		return TimeWindow{Phrase: phrase, NewestAgeDays: max(now.Sub(to).Hours()/24, 0), OldestAgeDays: now.Sub(from).Hours() / 24}, true
	}
	switch {
	case strings.Contains(q, "last night"):
		return window("last night", today.Add(-6*time.Hour), today.Add(6*time.Hour))
	case strings.Contains(q, "yesterday"):
		return window("yesterday", today.AddDate(0, 0, -1), today)
	case strings.Contains(q, "this morning"), strings.Contains(q, "this afternoon"),
		strings.Contains(q, "this evening"), strings.Contains(q, "tonight"), strings.Contains(q, "today"):
		return window("today", today, now)
	case strings.Contains(q, "last week"):
		monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
		return window("last week", monday.AddDate(0, 0, -7), monday)
	case strings.Contains(q, "this week"):
		monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
		return window("this week", monday, now)
	case strings.Contains(q, "last month"):
		first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		return window("last month", first.AddDate(0, -1, 0), first)
	}
	if m := reDaysAgo.FindStringSubmatch(q); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			n = numberWord[m[1]]
		}
		if strings.HasPrefix(m[2], "week") {
			start := today.AddDate(0, 0, -7*n)
			return window(m[0], start.AddDate(0, 0, -3), start.AddDate(0, 0, 4))
		}
		start := today.AddDate(0, 0, -n)
		return window(m[0], start, start.AddDate(0, 0, 1))
	}
	if m := reWeekday.FindStringSubmatch(q); m != nil {
		target := weekdays[m[1]]
		back := (int(today.Weekday()) - int(target) + 7) % 7
		start := today.AddDate(0, 0, -back)
		return window(m[1], start, start.AddDate(0, 0, 1))
	}
	return TimeWindow{}, false
}

var weekdays = map[string]time.Weekday{
	"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

type timeWindowKey struct{}

func withTimeWindow(ctx context.Context, w TimeWindow) context.Context {
	return context.WithValue(ctx, timeWindowKey{}, w)
}

func timeWindowFromContext(ctx context.Context) (TimeWindow, bool) {
	w, ok := ctx.Value(timeWindowKey{}).(TimeWindow)
	return w, ok
}

// scoreEpisodicCandidateIn is scoreEpisodicCandidate for a question about a period: the age term
// is the record's time match to the window (scaled to [0, 1]) in place of "newer is better".
func scoreEpisodicCandidateIn(w TimeWindow, ageDays, relevance float64) float64 {
	match := (w.TimeMatch(ageDays) - timeMatchFloor) / (1 - timeMatchFloor)
	return episodicRecencyWeight*match + episodicRelevanceWeight*relevance
}
