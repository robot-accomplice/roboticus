package core

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestSpinWhileBlocking_NonTerminalIsNoop pins the v1.0.6 rule that
// non-TTY output (pipes, file redirection, io.Discard, bytes.Buffer)
// produces ZERO spinner output. Otherwise log files and CI runs get
// cluttered with `\b` escape sequences and spinner characters.
func TestSpinWhileBlocking_NonTerminalIsNoop(t *testing.T) {
	var buf bytes.Buffer
	stop := SpinWhileBlocking(&buf)
	// Even with a brief delay, no spinner should be emitted — buf is
	// not a terminal.
	time.Sleep(200 * time.Millisecond)
	stop()
	if buf.Len() != 0 {
		t.Fatalf("non-TTY writer received %d bytes of spinner output; want 0 (content=%q)", buf.Len(), buf.String())
	}
}

// TestRunWithSpinner_NonTerminalStillRunsFn confirms the closure runs
// regardless of TTY status — the spinner is display-only, not a
// precondition for the work to execute.
func TestRunWithSpinner_NonTerminalStillRunsFn(t *testing.T) {
	var buf bytes.Buffer
	ran := false
	RunWithSpinner(&buf, "prefix: ", func() {
		ran = true
	})
	if !ran {
		t.Fatal("RunWithSpinner did not invoke fn on non-TTY writer; work must always run")
	}
	// Prefix should still appear even though spinner doesn't.
	if !strings.Contains(buf.String(), "prefix: ") {
		t.Fatalf("prefix missing from non-TTY output; got %q", buf.String())
	}
}

// TestRunWithSpinner_EmptyPrefixIsFine covers the degenerate case
// where a caller wants the spinner but no prefix. Should not panic,
// should not print a stray prefix, should still run fn.
func TestRunWithSpinner_EmptyPrefixIsFine(t *testing.T) {
	var buf bytes.Buffer
	ran := false
	RunWithSpinner(&buf, "", func() {
		ran = true
	})
	if !ran {
		t.Fatal("fn did not run with empty prefix")
	}
	if buf.Len() != 0 {
		t.Fatalf("empty prefix should produce zero output on non-TTY; got %q", buf.String())
	}
}

func TestFormatSpinnerFrameUsesBrightCyanByDefault(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv(spinnerColorEnv, "")
	got := formatSpinnerFrame('⠋')
	if !strings.Contains(got, ResolveTheme(ColorAlways, ThemeCyberpunk).Info()) || !strings.Contains(got, "⠋") || !strings.Contains(got, ResolveTheme(ColorAlways, ThemeCyberpunk).HardReset()) {
		t.Fatalf("colored spinner frame = %q, want bright cyan wrapped frame", got)
	}
}

func TestFormatSpinnerFrameRespectsNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv(spinnerColorEnv, "")
	if got := formatSpinnerFrame('⠋'); got != "⠋" {
		t.Fatalf("NO_COLOR spinner frame = %q, want uncolored frame", got)
	}
}

func TestFormatSpinnerFrameRespectsSpinnerColorDisable(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv(spinnerColorEnv, "never")
	if got := formatSpinnerFrame('|'); got != "|" {
		t.Fatalf("disabled spinner frame = %q, want uncolored frame", got)
	}
}

// TestSpinStopIsIdempotent confirms the returned stop function can
// be called multiple times safely. Callers using `defer stop()`
// plus an explicit `stop()` won't panic or deadlock.
func TestSpinStopIsIdempotent(t *testing.T) {
	var buf bytes.Buffer
	// isTerminal=true, or the exported wrapper returns a no-op for a bytes.Buffer and this test
	// races nothing. See spinWhileBlocking's comment.
	stop := spinWhileBlocking(&buf, true)
	stop()
	stop() // must not panic, must not deadlock
	stop()

	// The contract is that stopping is idempotent in EFFECT, not merely panic-free: the cursor is
	// restored exactly once. A second restore sequence means the once was bypassed, and an operator
	// whose terminal swallowed the extra escape would never see why.
	if got := strings.Count(buf.String(), "\x1b[?25h"); got != 1 {
		t.Errorf("cursor restored %d times across three stops, want exactly 1: the sync.Once is not holding", got)
	}
}

// TestSpinWhileBlocking_ConcurrentStop exercises the goroutine-safety
// of SpinStop from parallel callers. Not expected in real use but a
// cheap guarantee to make: internal channel close + sync.Once prevent
// panics.
func TestSpinWhileBlocking_ConcurrentStop(t *testing.T) {
	var buf bytes.Buffer
	stop := spinWhileBlocking(&buf, true)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop()
		}()
	}
	wg.Wait()

	// Ten concurrent stops must behave as ONE. The -race detector is the other half of this, but it
	// needs a flag; the cursor-restore count fails in a plain run too.
	if got := strings.Count(buf.String(), "\x1b[?25h"); got != 1 {
		t.Errorf("cursor restored %d times across ten concurrent stops, want exactly 1", got)
	}
	if !strings.Contains(buf.String(), "\x1b[?25l") {
		t.Error("the spinner never hid the cursor, so it never started and stopping it proves nothing")
	}
}
