package tools

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"testing"
)

// A subprocess killed by turn cancellation must not be recorded as a success.
//
// WHY THIS MATTERS: the exec tools fold a runner error into Output and return a nil Go error, so with
// Outcome unset the loop took its success path and toolExecutionStatus defaulted the status to
// "success". A command SIGKILLed by a barge-in was persisted as tool_calls.status="success". The
// content was honest and the status field lied, and an RCA reading the trail believes the field (#383).
func TestOutcomeForExecError_KilledOrCancelledIsUnconfirmed(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	live := context.Background()

	cases := map[string]struct {
		turnCtx, execCtx context.Context
		err              error
	}{
		"turn cancelled (barge-in, shutdown)": {cancelled, live, errors.New("signal: killed")},
		"tool timeout fired":                  {live, cancelled, errors.New("signal: killed")},
		"wrapped context.Canceled":            {live, live, context.Canceled},
		"wrapped DeadlineExceeded":            {live, live, context.DeadlineExceeded},
		"runner reports the kill as text":     {live, live, errors.New("exit status: signal: killed")},
	}
	for name, c := range cases {
		if got := OutcomeForExecError(c.turnCtx, c.execCtx, c.err); got != OutcomeUnconfirmed {
			t.Errorf("%s: outcome = %v, want OutcomeUnconfirmed", name, got)
		}
	}
}

// The boundary that protects the existing trail: an ordinary non-zero exit is a NORMAL result.
//
// `grep` reports exit 1 when it matches nothing, and `test`/`diff` use exit status as their answer.
// Relabelling those as failures would rewrite the status of ordinary, successful tool use across the
// whole recorded history, so the classifier claims ONLY termination-by-signal and cancellation and
// leaves everything else to the caller's existing inference.
func TestOutcomeForExecError_OrdinaryExitStatusIsNotClaimed(t *testing.T) {
	live := context.Background()

	// A real non-zero exit, produced rather than hand-built, so the test cannot drift from what the
	// os/exec package actually returns. `false` exits 1 with no shell involved.
	realExit := exec.Command("false").Run()
	if realExit == nil {
		t.Fatal("expected a non-zero exit error from the fixture command")
	}

	cases := map[string]error{
		"grep found nothing (real exit 1)": realExit,
		"command not found":                errors.New("exec: \"nosuchbinary\": executable file not found in $PATH"),
		"permission denied":                errors.New("fork/exec /tmp/x: permission denied"),
	}
	for name, err := range cases {
		if got := OutcomeForExecError(live, live, err); got != OutcomeUnknown {
			t.Errorf("%s: outcome = %v, want OutcomeUnknown so the caller's existing handling stands", name, got)
		}
	}

	if got := OutcomeForExecError(live, live, nil); got != OutcomeUnknown {
		t.Errorf("a nil error must claim nothing, got %v", got)
	}
}

// A signalled process is recognised through the typed error too, not only its message text, so the
// classification does not depend on a runner's wording.
func TestOutcomeForExecError_SignalledProcessIsDetectedTypedly(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skipf("cannot start the fixture process: %v", err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Skipf("cannot signal the fixture process: %v", err)
	}
	err := cmd.Wait()
	if err == nil {
		t.Skip("fixture was not reported as signalled on this platform")
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Skipf("not an ExitError on this platform: %v", err)
	}
	if got := OutcomeForExecError(context.Background(), context.Background(), err); got != OutcomeUnconfirmed {
		t.Errorf("a signal-terminated process must be Unconfirmed, got %v (err=%v)", got, err)
	}
}
