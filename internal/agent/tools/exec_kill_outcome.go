package tools

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"syscall"
)

// OutcomeForExecError classifies a subprocess runner error for the recorded trail, returning
// OutcomeUnknown when the tool's existing inference should stand.
//
// THE DEFECT THIS CLOSES (#383): the exec-backed tools fold a runner error into Result.Output and
// return a nil Go error, leaving Result.Outcome unset. The loop then takes its success path and
// toolExecutionStatus defaults an unset outcome to "success", so a subprocess KILLED by turn
// cancellation - a barge-in, a shutdown - was persisted as tool_calls.status="success". The Output
// text carried the error, so the content was honest while the status field lied, and an RCA reading
// status trusts the field over the prose.
//
// WHY UNCONFIRMED RATHER THAN FAILED: a killed command may already have done its work. It can have
// written files, sent a request, or moved money before the signal arrived, and we cannot know from
// here. OutcomeUnconfirmed exists for exactly this ("DELIVERED but its result was not observed...
// MAY have taken effect"), and its own contract warns that calling a possibly-landed action "failed"
// both misrecords the state and pulls a weak model into retrying a side effect that already happened.
//
// WHY NOT CLASSIFY EVERY RUNNER ERROR: a non-zero exit is a NORMAL bash result. `grep` reports 1 when
// it matches nothing, and relabelling that as a failure would rewrite the status of ordinary,
// successful tool use across the whole trail. Only termination-by-signal and context cancellation are
// claimed here; everything else returns OutcomeUnknown and is left to the caller's existing handling.
func OutcomeForExecError(turnCtx, execCtx context.Context, err error) Outcome {
	if err == nil {
		return OutcomeUnknown
	}
	// The turn itself was cancelled (barge-in, shutdown): whatever the subprocess had done by then
	// stands, and nothing observed its completion.
	if turnCtx != nil && turnCtx.Err() != nil {
		return OutcomeUnconfirmed
	}
	// The tool's own timeout fired. Same epistemics: the command was mid-flight when it was stopped.
	if execCtx != nil && execCtx.Err() != nil {
		return OutcomeUnconfirmed
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return OutcomeUnconfirmed
	}
	// Terminated by a signal rather than exiting on its own. SIGKILL is the reap path; SIGTERM and
	// SIGINT are the same story from the process's point of view.
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return OutcomeUnconfirmed
		}
	}
	// Some runners surface a kill as text rather than a typed ExitError. Checked last and narrowly,
	// so it cannot swallow an ordinary non-zero exit.
	if lower := strings.ToLower(err.Error()); strings.Contains(lower, "signal: killed") ||
		strings.Contains(lower, "context canceled") ||
		strings.Contains(lower, "context deadline exceeded") {
		return OutcomeUnconfirmed
	}
	return OutcomeUnknown
}
