package modelbench

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/pipeline"
)

type captureRunner struct {
	cfg     pipeline.Config
	input   pipeline.Input
	outcome *pipeline.Outcome
}

func (r *captureRunner) Run(_ context.Context, cfg pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.cfg = cfg
	r.input = input
	if r.outcome != nil {
		if r.outcome.TurnID == "" {
			r.outcome.TurnID = input.TurnID
		}
		return r.outcome, nil
	}
	return &pipeline.Outcome{Content: "ok", TurnID: input.TurnID}, nil
}

func TestPipelinePromptSender_UsesBenchmarkPreset(t *testing.T) {
	runner := &captureRunner{}
	dispatch, err := PipelinePromptSender(runner, nil, "Duncan")(t.Context(), "provider/model", "hello", time.Second)
	if err != nil {
		t.Fatalf("PipelinePromptSender: %v", err)
	}
	if dispatch.ResponseText != "ok" {
		t.Fatalf("response = %q, want ok", dispatch.ResponseText)
	}
	if runner.cfg.ChannelLabel != "benchmark" {
		t.Fatalf("channel label = %q, want benchmark", runner.cfg.ChannelLabel)
	}
	if runner.input.Platform != "benchmark" {
		t.Fatalf("input platform = %q, want benchmark", runner.input.Platform)
	}
	if runner.input.ModelOverride != "provider/model" {
		t.Fatalf("model override = %q, want provider/model", runner.input.ModelOverride)
	}
	if !runner.input.NoEscalate {
		t.Fatalf("benchmark sender must disable escalation: %#v", runner.input)
	}
}

func TestPipelinePromptSender_PropagatesResponseRejected(t *testing.T) {
	runner := &captureRunner{
		outcome: &pipeline.Outcome{
			Content:          "We couldn't complete the requested file write.",
			ResponseRejected: true,
		},
	}
	dispatch, err := PipelinePromptSender(runner, nil, "Duncan")(t.Context(), "provider/model", "hello", time.Second)
	if err != nil {
		t.Fatalf("PipelinePromptSender: %v", err)
	}
	if !dispatch.ResponseRejected {
		t.Fatal("expected ResponseRejected=true on withheld framework outcome")
	}
}

// A model that writes its solution AND a test file used to have both concatenated into one
// buffer, giving two `package` clauses; the Go parser then failed, extraction returned nothing,
// and the CODING oracle scored 0.05. Behaving better scored worse (v1.6.0 premortem S4).
func TestPickPrimaryArtifactPrefersSolutionOverTest(t *testing.T) {
	solution := "package main\n\nfunc Reverse(s string) string { return s }\n"
	testFile := "package main\n\nimport \"testing\"\n\nfunc TestReverse(t *testing.T) {}\n"

	if got := pickPrimaryArtifact([]string{solution, testFile}); got != solution {
		t.Fatalf("solution must win over the test file, got %q", got)
	}
	// A later revision of the solution supersedes the earlier draft.
	revised := "package main\n\nfunc Reverse(s string) string { return \"real\" }\n"
	if got := pickPrimaryArtifact([]string{solution, testFile, revised}); got != revised {
		t.Fatalf("the latest non-test write must win, got %q", got)
	}
	if got := pickPrimaryArtifact(nil); got != "" {
		t.Fatalf("no writes must yield empty (grader falls back to chat), got %q", got)
	}
	// All-tests is degenerate but must not return nothing.
	if got := pickPrimaryArtifact([]string{testFile}); got != testFile {
		t.Fatalf("an all-test set must still yield something, got %q", got)
	}
}
