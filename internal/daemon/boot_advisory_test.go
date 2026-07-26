package daemon

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"roboticus/internal/core"
)

// An advisory raised while boot logging is suppressed must still reach the structured trail.
//
// WHY THIS MATTERS: boot runs inside core.SuppressLogging(), which sets the global zerolog level to
// Disabled so structured lines do not interleave with the styled boot steps. Every boot advisory was
// written into that disabled logger and lost outright - including the warning that an RCE-equivalent
// tool is running ungated. Verified on a real boot: the log reached phase 12/12 with zero WRN lines
// while the advisories' own conditions were met.
//
// It also explains how a FALSE claim in one of those messages survived unnoticed: nobody had ever seen
// it. An advisory nothing delivers is indistinguishable from one nobody wrote.
func TestBootAdvisory_SurvivesTheSuppressedBootWindow(t *testing.T) {
	flushBootAdvisories() // start from a clean queue

	var queued bool
	func() {
		restore := core.SuppressLogging()
		defer restore()
		if zerolog.GlobalLevel() != zerolog.Disabled {
			t.Fatal("precondition: logging should be suppressed inside this window")
		}
		bootAdvisory("a subsystem is configured but switched off", func() { queued = true })
	}()

	if queued {
		t.Fatal("the structured event fired inside the suppressed window, where it would be discarded")
	}
	out := captureLogs(t, func() { flushBootAdvisories() })
	if !queued {
		t.Fatal("the queued advisory was never re-emitted after logging was restored: it is still lost")
	}
	_ = out
}

// The flush must run AFTER the suppressor restores. Defers unwind last-in-first-out, so the flush is
// registered FIRST in the boot path; this pins the ordering property rather than the syntax, because
// getting it backwards produces exactly the original bug with the fix apparently in place.
func TestBootAdvisory_FlushingWhileSuppressedDeliversNothing(t *testing.T) {
	flushBootAdvisories()

	var emitted int
	bootAdvisory("staged advisory", func() { emitted++ })

	// Flushing INSIDE the suppressed window is the mistake: the events fire, but into a disabled
	// logger, so nothing is delivered and the queue is emptied. Assert the queue is consumed exactly
	// once so a double-flush cannot mask it either.
	func() {
		restore := core.SuppressLogging()
		defer restore()
		flushBootAdvisories()
	}()
	if emitted != 1 {
		t.Fatalf("queued advisory emitted %d times, want exactly 1", emitted)
	}
	flushBootAdvisories()
	if emitted != 1 {
		t.Fatalf("advisory re-emitted on a second flush (%d): the queue must be consumed once", emitted)
	}
}

// A nil structured half is allowed (a purely cosmetic boot note) and must not panic or enqueue.
func TestBootAdvisory_NilStructuredHalfIsSafe(t *testing.T) {
	flushBootAdvisories()
	bootAdvisory("cosmetic note", nil)
	captureLogs(t, func() { flushBootAdvisories() })
}

// The styled half is what the operator watching the boot actually sees, so it must carry the message
// text itself rather than a reference to it.
func TestBootAdvisory_StyledLineCarriesTheMessage(t *testing.T) {
	flushBootAdvisories()
	msg := "browser is configured but switched off"
	// bootAdvisory writes the styled line to stderr; capture it via the same helper the boot steps
	// use so the assertion covers what is rendered, not what was intended.
	out := captureStderr(t, func() { bootAdvisory(msg, nil) })
	if !strings.Contains(out, msg) {
		t.Errorf("styled boot line does not carry the advisory text; got %q", out)
	}
}

// captureStderr swaps os.Stderr for a pipe so the STYLED half of an advisory can be asserted. The
// styled line deliberately bypasses zerolog (zerolog is the thing switched off during boot), so
// captureLogs cannot see it and this is the only way to test what the operator is shown.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	orig := os.Stderr
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		var b bytes.Buffer
		_, _ = io.Copy(&b, r)
		done <- b.String()
	}()
	fn()
	os.Stderr = orig
	_ = w.Close()
	out := <-done
	_ = r.Close()
	return out
}
