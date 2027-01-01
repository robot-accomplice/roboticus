package llm

import (
	"context"
	"errors"
	"roboticus/internal/ledgervocab"
	"testing"
	"time"
)

// recordingAuthorizer counts how often it is asked and answers a fixed way.
type recordingAuthorizer struct {
	calls        int
	allow        bool
	lastModel    string
	lastFault    string
	lastErasures []string
}

func (a *recordingAuthorizer) AuthorizeFaultedRun(_ context.Context, model, fault string, erases []string) bool {
	a.calls++
	a.lastModel, a.lastFault, a.lastErasures = model, fault, erases
	return a.allow
}

// faultingRequest builds an exercise run where EVERY row carries a framework fault, so a
// per-row prompt would be unmistakable against a per-run one.
func faultingRequest(models []string) ExerciseRequest {
	intent := IntentToolUse
	return ExerciseRequest{
		Models:       models,
		IntentFilter: &intent,
		Iterations:   2,
		SendPrompt: func(_ context.Context, _, _ string, _ time.Duration) (PromptDispatch, error) {
			return PromptDispatch{
				ResponseText: "Done.",
				LatencyMs:    1,
				ToolFaults: []ToolFault{{
					ToolName: "write_file",
					Status:   ledgervocab.ToolCallStatusDeniedSandbox,
					Output:   "absolute paths must be in allowed_paths list",
				}},
			}, nil
		},
		SendWarmup: func(_ context.Context, _ string, _ time.Duration) WarmupResult {
			return WarmupResult{LatencyMs: 1}
		},
		IsLocal:      func(string) bool { return true },
		ModelTimeout: func(string) time.Duration { return time.Second },
	}
}

// TestExerciseModels_AsksExactlyOncePerRun pins the "not per row, not per model" requirement.
//
// A framework fault is a property of the ENVIRONMENT, not of the row that happened to surface it.
// Asking again for every affected row would train an operator to dismiss the prompt unread, which
// is worse than not asking: the second question in that prompt is the one protecting the stored
// baseline from being overwritten by a run already known to be faulty.
func TestExerciseModels_AsksExactlyOncePerRun(t *testing.T) {
	auth := &recordingAuthorizer{allow: true}
	ctx := WithBenchmarkFaultAuthorizer(context.Background(), auth)

	// Two models x 2 iterations x every row faulted: many opportunities to over-ask.
	if _, err := ExerciseModels(ctx, faultingRequest([]string{"m1", "m2"})); err != nil {
		t.Fatalf("ExerciseModels: %v", err)
	}
	if auth.calls != 1 {
		t.Fatalf("operator asked %d times, want exactly 1 for the whole run", auth.calls)
	}
	if auth.lastFault == "" {
		t.Error("the prompt was given no fault to show; an operator cannot judge what they cannot see")
	}
	if len(auth.lastErasures) != 2 {
		t.Errorf("erasesModels = %v, want both models: the cost of continuing is losing THEIR "+
			"stored baselines, and a prompt that understates that is misleading", auth.lastErasures)
	}
}

// Declining must ABANDON the run with a distinguishable error, so the caller cannot mistake a
// stopped run for a finished one. Only a completed run replaces the stored baseline.
func TestExerciseModels_AbandonsWhenOperatorDeclines(t *testing.T) {
	auth := &recordingAuthorizer{allow: false}
	ctx := WithBenchmarkFaultAuthorizer(context.Background(), auth)

	report, err := ExerciseModels(ctx, faultingRequest([]string{"m1"}))
	if !errors.Is(err, ErrBenchmarkAbandoned) {
		t.Fatalf("err = %v, want ErrBenchmarkAbandoned: a caller that cannot tell an abandoned run "+
			"from a completed one will overwrite the baseline the operator just protected", err)
	}
	if len(report.Models) == 0 {
		t.Error("the partial report was discarded; what WAS measured before the pause is still evidence")
	}
}

// NIL AUTHORIZER MEANS UNATTENDED: a cron sweep or CI job has nobody to ask, so the run completes
// as it always did rather than blocking forever on a question no one will answer.
func TestExerciseModels_UnattendedRunIsUnchangedByFaultDetection(t *testing.T) {
	report, err := ExerciseModels(context.Background(), faultingRequest([]string{"m1"}))
	if err != nil {
		t.Fatalf("an unattended run must not fail on a framework fault: %v", err)
	}
	if len(report.Models) != 1 {
		t.Fatalf("report holds %d models, want 1", len(report.Models))
	}
}
