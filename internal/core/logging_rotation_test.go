package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Retention must leave exactly as many files as it promises days.
//
// Encodes WHY: server.log_max_days was defined, defaulted to 7 and documented in
// the config schema while being read by NOTHING, so the daemon appended to one
// roboticus.log for 40 days. A search then returned five-week-old lines with
// nothing marking them stale, and that stale evidence cost a live diagnosis its
// first wrong turn. Retention that exists only in config is worse than none,
// because the operator believes it is running.
func TestPruneDaemonLogs_KeepsExactlyTheRetentionWindow(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 7, 29, 10, 0, 0, 0, time.UTC)
	for i := range 20 {
		day := now.AddDate(0, 0, -i)
		if err := os.WriteFile(filepath.Join(dir, DaemonLogFileNameFor(day)), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := PruneDaemonLogs(dir, 7, now); err != nil {
		t.Fatalf("PruneDaemonLogs: %v", err)
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 7 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("kept %d files %v, want 7: the day count and the file count are the same number", len(entries), names)
	}
	// The window is inclusive of today, so the oldest kept day is now-6.
	oldest := DaemonLogFileNameFor(now.AddDate(0, 0, -6))
	if _, err := os.Stat(filepath.Join(dir, oldest)); err != nil {
		t.Errorf("the oldest in-window day %s was pruned: %v", oldest, err)
	}
	if _, err := os.Stat(filepath.Join(dir, DaemonLogFileNameFor(now))); err != nil {
		t.Errorf("today's log was pruned: %v", err)
	}
}

// Retention must never touch a file it did not create.
//
// Encodes WHY: the legacy undated roboticus.log holds real operator history. A
// retention setting deleting a file outside its own naming scheme would destroy
// data the operator never offered up, and would do it silently.
func TestPruneDaemonLogs_LeavesForeignFilesAlone(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 7, 29, 10, 0, 0, 0, time.UTC)
	keep := []string{"roboticus.log", "launchd.err.log", "notes.txt"}
	for _, name := range keep {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := DaemonLogFileNameFor(now.AddDate(0, 0, -30))
	if err := os.WriteFile(filepath.Join(dir, old), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	removed, err := PruneDaemonLogs(dir, 7, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Errorf("removed %d, want only the one out-of-window dated file", removed)
	}
	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("retention deleted %q, which it did not create: %v", name, err)
		}
	}
}

// maxDays <= 0 must disable pruning, not erase the log.
//
// Encodes WHY: "keep zero days" is never what an unset value means, and a
// retention default that wiped the log would only be discovered once the
// evidence was already gone.
func TestPruneDaemonLogs_NonPositiveRetentionDeletesNothing(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 7, 29, 10, 0, 0, 0, time.UTC)
	name := DaemonLogFileNameFor(now.AddDate(0, 0, -400))
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, maxDays := range []int{0, -1} {
		if removed, err := PruneDaemonLogs(dir, maxDays, now); err != nil || removed != 0 {
			t.Fatalf("maxDays=%d removed %d (err %v), want 0", maxDays, removed, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		t.Fatalf("a very old log was deleted under disabled retention: %v", err)
	}
}

// Crossing midnight must open the new day's file, not keep appending to yesterday.
func TestDailyLogWriter_RollsOverAtTheDayBoundary(t *testing.T) {
	dir := t.TempDir()
	day1 := time.Date(2026, 7, 29, 23, 59, 0, 0, time.UTC)
	w, err := newDailyLogWriter(dir, 7, day1)
	if err != nil {
		t.Fatal(err)
	}
	w.now = func() time.Time { return day1 }
	defer func() { _ = w.Close() }()
	if _, err := w.Write([]byte("first day\n")); err != nil {
		t.Fatal(err)
	}

	// Advance the clock across midnight; the next write must roll over on its own.
	day2 := day1.AddDate(0, 0, 1)
	w.now = func() time.Time { return day2 }
	if _, err := w.Write([]byte("second day\n")); err != nil {
		t.Fatal(err)
	}

	for _, day := range []time.Time{day1, day2} {
		if _, err := os.Stat(filepath.Join(dir, DaemonLogFileNameFor(day))); err != nil {
			t.Errorf("no log file for %s: %v", day.Format(daemonLogDayFormat), err)
		}
	}
	got, err := os.ReadFile(filepath.Join(dir, DaemonLogFileNameFor(day2)))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "second day\n" {
		t.Fatalf("day two file = %q, want only that day's line; a write after rollover "+
			"landing in yesterday's file is the bug rotation exists to prevent", got)
	}
}
