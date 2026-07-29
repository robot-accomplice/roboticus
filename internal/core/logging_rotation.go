// Code organization: part of package core, split from logging.go (~500-line cap):
// daily log-file rotation and retention for the daemon's operational log.

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// daemonLogDatePattern matches the dated daemon log files this writer produces.
// Undated files (the legacy roboticus.log) deliberately do not match: retention
// only ever removes files it created, so an operator's own kept log is never a
// casualty of a retention setting.
var daemonLogDatePattern = regexp.MustCompile(`^roboticus\.(\d{4}-\d{2}-\d{2})\.log$`)

const daemonLogDayFormat = "2006-01-02"

// DaemonLogFileNameFor returns the daemon log file name for a given day.
func DaemonLogFileNameFor(day time.Time) string {
	return fmt.Sprintf("roboticus.%s.log", day.Format(daemonLogDayFormat))
}

// dailyLogWriter writes the daemon's operational log to one file PER DAY, rolling
// over at the day boundary and pruning older days beyond the retention window.
//
// The previous sink opened a single roboticus.log with O_APPEND and never rotated
// or pruned, while server.log_max_days was defined, defaulted and documented but
// read by nothing. The result was one 40-day file: a search for any string found
// five-week-old lines with nothing to mark them as old, so stale evidence read as
// current and cost a live diagnosis its first wrong turn. Retention that exists
// only in config is worse than none, because the operator believes it is running.
type dailyLogWriter struct {
	mu      sync.Mutex
	dir     string
	maxDays int
	day     string
	file    *os.File
	// now is the clock seam. Rollover is the whole behaviour of this type and it
	// only happens at a day boundary, so without an injectable clock the one thing
	// worth testing could only be observed by waiting for midnight.
	now func() time.Time
}

// newDailyLogWriter opens today's log file and prunes anything outside the window.
func newDailyLogWriter(dir string, maxDays int, now time.Time) (*dailyLogWriter, error) {
	w := &dailyLogWriter{dir: dir, maxDays: maxDays, now: time.Now}
	if err := w.openFor(now); err != nil {
		return nil, err
	}
	return w, nil
}

// Write appends to today's file, rolling over first when the day has changed.
// The day is re-derived per write rather than on a timer so a daemon that runs
// across midnight rotates without a background goroutine to supervise.
func (w *dailyLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	if now.Format(daemonLogDayFormat) != w.day {
		if err := w.openFor(now); err != nil {
			// Keep writing to the previous day's file rather than dropping the line:
			// a log sink that discards output because it could not rotate destroys
			// exactly the evidence rotation exists to keep readable.
			if w.file != nil {
				return w.file.Write(p)
			}
			return 0, err
		}
	}
	return w.file.Write(p)
}

func (w *dailyLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

// openFor switches the sink to the given day's file and prunes the window.
func (w *dailyLogWriter) openFor(day time.Time) error {
	if err := os.MkdirAll(w.dir, 0o700); err != nil {
		return fmt.Errorf("create log dir %s: %w", w.dir, err)
	}
	path := filepath.Join(w.dir, DaemonLogFileNameFor(day))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open log file %s: %w", path, err)
	}
	if w.file != nil {
		_ = w.file.Close()
	}
	w.file = f
	w.day = day.Format(daemonLogDayFormat)
	// Prune on rollover rather than on a schedule: rollover is the only moment the
	// set of in-window days actually changes.
	_, _ = PruneDaemonLogs(w.dir, w.maxDays, day)
	return nil
}

// PruneDaemonLogs removes dated daemon log files older than the retention window,
// leaving at most maxDays files: the day count and the file count are the same
// number, which is what the setting says.
//
// A maxDays of zero or less disables pruning rather than deleting everything. The
// destructive reading of "keep zero days" is never what an unset value means, and
// a retention default that silently erased the log would be discovered only after
// the evidence was gone.
func PruneDaemonLogs(dir string, maxDays int, now time.Time) (int, error) {
	if maxDays <= 0 {
		return 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read log dir %s: %w", dir, err)
	}
	// The window is inclusive of today, so maxDays=7 keeps today plus six.
	cutoff := now.AddDate(0, 0, -(maxDays - 1)).Format(daemonLogDayFormat)
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := daemonLogDatePattern.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		// Dates in this format sort lexicographically, so a string compare is the
		// comparison; parsing back to time.Time would add failure modes for nothing.
		if strings.Compare(m[1], cutoff) >= 0 {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
			removed++
		}
	}
	return removed, nil
}
