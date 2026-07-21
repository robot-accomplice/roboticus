package admin

import (
	"bytes"
	"strings"
	"testing"
)

// TestMechanicStepRendersResultWithoutSpinnerBytesOnNonTTY proves the spinner
// wrapper (a) runs the step's work, (b) renders the resolved line, and (c)
// leaks ZERO spinner control bytes into a non-TTY writer. The last point is the
// load-bearing invariant: mechanic output is captured by pipes, CI, and `--json`
// callers, and a cursor-hide (\x1b[?25l) or backspace (\b) bleeding into that
// capture would corrupt it. SpinWhileBlocking is documented to no-op off-TTY;
// this asserts the mechanic step honors that end to end.
func TestMechanicStepRendersResultWithoutSpinnerBytesOnNonTTY(t *testing.T) {
	var buf bytes.Buffer
	called := false
	got := mechanicStepTo(&buf, false, "test_step", func() mechanicRepairAction {
		called = true
		return mechanicRepairAction{Name: "test_step", Status: "healthy", Detail: "all good"}
	})
	if !called {
		t.Fatal("mechanicStepTo did not invoke the work fn")
	}
	if got.Status != "healthy" || got.Detail != "all good" {
		t.Fatalf("returned action mismatch: %+v", got)
	}
	out := buf.String()
	if !strings.Contains(out, "test_step") || !strings.Contains(out, "all good") {
		t.Fatalf("rendered line missing step name/detail: %q", out)
	}
	if strings.Contains(out, "\x1b[?25l") || strings.Contains(out, "\b") {
		t.Fatalf("spinner control bytes leaked into non-TTY output: %q", out)
	}
}

// TestMechanicStepJSONModeRunsWorkSilently proves that under --json the step
// still performs its work (so the report map is populated) but writes NOTHING to
// the human writer — no prefix, no spinner, no resolved line — keeping the JSON
// surface clean.
func TestMechanicStepJSONModeRunsWorkSilently(t *testing.T) {
	var buf bytes.Buffer
	called := false
	mechanicStepTo(&buf, true, "test_step", func() mechanicRepairAction {
		called = true
		return mechanicRepairAction{Name: "test_step", Status: "healthy", Detail: "x"}
	})
	if !called {
		t.Fatal("work fn must still run in JSON mode (report population depends on it)")
	}
	if buf.Len() != 0 {
		t.Fatalf("JSON mode wrote %d bytes to the human writer; want 0 (got %q)", buf.Len(), buf.String())
	}
}

// TestMechanicDomainProgressNilOnNonTTY proves the per-domain liveness callback is
// nil for a non-TTY writer (a pipe, CI, file redirection, or a test buffer). That
// nil flows into Options.Progress unchanged, so RunMechanic stays completely silent
// off-TTY — the transient "[i/N] <domain> …" line and its clear sequence must never
// bleed into captured maintenance output. It gates on the SAME check the spinner
// uses, so this is the companion assertion to the spinner's own no-op-off-TTY rule.
func TestMechanicDomainProgressNilOnNonTTY(t *testing.T) {
	var buf bytes.Buffer
	if mechanicDomainProgress(&buf) != nil {
		t.Fatal("mechanicDomainProgress must return nil for a non-TTY writer so the pass stays silent")
	}
	if buf.Len() != 0 {
		t.Fatalf("building the progress callback wrote %d bytes off-TTY; want 0 (got %q)", buf.Len(), buf.String())
	}
}
