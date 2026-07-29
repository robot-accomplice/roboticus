// Code organization: part of package models, split from models_progress.go
// (~500-line cap): the between-rows activity indicator for `models exercise`.

package models

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/hostresources"
)

// exerciseActivityTick is how often the waiting line redraws. It matches the
// spinner cadence in internal/core so the two never visibly disagree.
const exerciseActivityTick = 120 * time.Millisecond

// exerciseActivity is the single waiting line shown between result rows.
//
// A row on a local model can take two minutes, and the run printed nothing in
// between, so a working exercise was indistinguishable from a hung one.
//
// It is deliberately ONE shared line rather than a spinner per row. Rows are
// written atomically under the orchestrator's output mutex precisely because a
// local lane and N cloud lanes render concurrently; an earlier "print the prefix
// now, close the line later" design let one lane close another lane's prefix and
// cross-wired the label with the response. This indicator therefore never holds a
// partial row: it erases itself before a row is written and redraws afterwards,
// under its own mutex, so it cannot interleave with a row no matter which lane
// emits it.
type exerciseActivity struct {
	mu        sync.Mutex
	w         io.Writer
	tty       bool
	shown     bool
	frame     int
	completed int
	total     int
	started   time.Time
	waitSince time.Time
	stop      chan struct{}
	done      chan struct{}
}

// activeExerciseActivity is the indicator the render callback yields to. The
// callback is a free function handed to the orchestrator, so there is nowhere
// else to thread this through. Nil means no indicator (piped output, or a run
// that never started one) and every method below is nil-safe.
var activeExerciseActivity *exerciseActivity

// startExerciseActivity begins the waiting line. On a non-terminal writer it
// returns an indicator that draws nothing, so piped output and captured logs stay
// free of animation frames.
func startExerciseActivity(w io.Writer, total int) *exerciseActivity {
	a := &exerciseActivity{
		w:         w,
		tty:       core.IsTerminalWriter(w),
		total:     total,
		started:   time.Now(),
		waitSince: time.Now(),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	activeExerciseActivity = a
	if !a.tty {
		close(a.done)
		return a
	}
	go a.run()
	return a
}

func (a *exerciseActivity) run() {
	defer close(a.done)
	ticker := time.NewTicker(exerciseActivityTick)
	defer ticker.Stop()
	for {
		select {
		case <-a.stop:
			return
		case <-ticker.C:
			a.mu.Lock()
			a.erase()
			a.frame++
			a.draw()
			a.mu.Unlock()
		}
	}
}

// WithRowWrite runs fn with the waiting line erased, then redraws it. It is the
// only way a row may be written while the indicator is live.
func (a *exerciseActivity) WithRowWrite(fn func()) {
	if a == nil || !a.tty {
		fn()
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.erase()
	fn()
	a.completed++
	a.waitSince = time.Now()
	a.draw()
}

// Stop erases the line and waits for the redraw goroutine to exit, so whatever
// the caller prints next lands on a clean line.
func (a *exerciseActivity) Stop() {
	if a == nil {
		return
	}
	if a.tty {
		close(a.stop)
		<-a.done
		a.mu.Lock()
		a.erase()
		a.mu.Unlock()
	}
	if activeExerciseActivity == a {
		activeExerciseActivity = nil
	}
}

// draw writes the waiting line. Caller holds the mutex.
func (a *exerciseActivity) draw() {
	frame := core.SpinnerFrames[a.frame%len(core.SpinnerFrames)]
	// Both numbers, because they answer different questions and neither substitutes
	// for the other: the per-prompt wait says whether THIS call is wedged (it resets
	// at every completed row, so a stuck call is the only thing that makes it climb),
	// and the run total says how far along the whole exercise is. Showing only the
	// run total put a number beside "waiting on the model" that grows regardless of
	// whether the model is progressing.
	// The row being WAITED ON, formatted and padded exactly like a finished row's index so it
	// lands in the same column. A completed count restated what the row above already showed,
	// and sat in its own column, so the live line read as a different kind of output from the
	// table it belongs to.
	next := a.completed + 1
	if next > a.total {
		next = a.total
	}
	digits := max(len(fmt.Sprintf("%d", a.total)), 2)
	index := fmt.Sprintf("[%*d/%*d]", digits, next, digits, a.total)
	// Bright yellow, and ONLY the glyph: the spinner is the one moving thing on a static
	// table, so colouring it is what makes "still working" readable at a glance, while
	// colouring the text beside it would compete with the graded rows below. Through the
	// theme rather than a raw escape, so --color never and a piped writer stay clean.
	line := fmt.Sprintf("%s%s %-*s  waiting %s on this prompt, %s total",
		activityIndent, benchmarkCLITheme().CLIWarn(string(frame)),
		benchmarkProgressIndexWidth(a.total), index,
		time.Since(a.waitSince).Round(time.Second),
		time.Since(a.started).Round(time.Second))
	// A failed write to the terminal is not worth surfacing: this line is
	// cosmetic, and reporting it would interrupt the run it exists to narrate.
	_, _ = fmt.Fprint(a.w, line)
	a.shown = true
}

// erase clears the waiting line in place. Caller holds the mutex.
func (a *exerciseActivity) erase() {
	if !a.shown {
		return
	}
	// \r then spaces then \r: the line is rewritten in place rather than scrolled,
	// so the finished rows above it are never disturbed.
	_, _ = fmt.Fprint(a.w, "\r"+strings.Repeat(" ", exerciseActivityEraseWidth)+"\r")
	a.shown = false
}

// exerciseActivityEraseWidth is wide enough to blank the longest waiting line
// this draws. Erasing by width rather than an ANSI clear keeps the behaviour the
// same on terminals that handle clear sequences differently.
const exerciseActivityEraseWidth = 80

// startExerciseActivityOnce starts the waiting line for the first model plan only.
// OnPromptHeader fires once PER MODEL, but the line is a property of the run, so
// a second start would orphan the first indicator's goroutine still drawing to the
// same terminal row.
func startExerciseActivityOnce(totalPrompts int) {
	if activeExerciseActivity != nil {
		return
	}
	startExerciseActivity(os.Stdout, totalPrompts)
}

// warnIfHostWasContended prints the verdict when the host was too loaded for the
// measurement to describe the model rather than the machine.
//
// It warns rather than fails: the rows are still real and worth keeping, and an
// operator who knowingly benchmarks on a busy host should not be blocked. What
// must not happen is the number travelling onward with no mark on it.
// activityIndent puts the spinner INSIDE the row indent, so the index that follows starts in the
// same column as a finished row's. benchmarkFieldIndent is four spaces, and the spinner plus its
// trailing space occupies the last two of them.
const activityIndent = "  "

// warnIfLedgerWasUnreadable states, once per run, that some rows were graded without their tool
// evidence.
//
// The per-row note is the precise surface and belongs there. This exists because it is also the
// only surface: a rationale scrolls past in a 35-row table, and a run whose tool grades are
// partly unsupported must not end looking like a clean run. The previous alternative was a
// zerolog line per unreadable CALL, which wrote a wall of red through the table and read as the
// application collapsing rather than as a bounded evidence gap.
func warnIfLedgerWasUnreadable(faults []string) {
	if len(faults) == 0 {
		return
	}
	theme := benchmarkCLITheme()
	fmt.Println()
	fmt.Println(theme.CLIWarn(fmt.Sprintf(
		"%s%d row(s) were graded without their tool evidence; their TOOL_USE and CODING scores are unsupported.",
		benchmarkFieldIndent, len(faults))))
	for _, f := range dedupeCounted(faults) {
		fmt.Println(theme.CLIMuted(benchmarkFieldIndent + "  " + f))
	}
}

// dedupeCounted collapses repeated fault text to one line each, with a count. One run can produce
// the same fault on every row, and 35 identical lines is the wall of noise this is replacing.
func dedupeCounted(items []string) []string {
	counts := map[string]int{}
	var order []string
	for _, it := range items {
		if _, seen := counts[it]; !seen {
			order = append(order, it)
		}
		counts[it]++
	}
	out := make([]string, 0, len(order))
	for _, it := range order {
		if counts[it] > 1 {
			out = append(out, fmt.Sprintf("%s (x%d)", it, counts[it]))
			continue
		}
		out = append(out, it)
	}
	return out
}

func warnIfHostWasContended(snapshots []hostresources.Snapshot) {
	verdict := hostresources.WorstContention(snapshots, runtime.NumCPU())
	if !verdict.Contended {
		return
	}
	theme := benchmarkCLITheme()
	fmt.Println()
	fmt.Println(theme.CLIError(benchmarkFieldIndent + "Host was contended during this run; treat these numbers as indicative, not a baseline."))
	for _, r := range verdict.Reasons {
		fmt.Println(theme.CLIMuted(benchmarkFieldIndent + "  " + r))
	}
}
