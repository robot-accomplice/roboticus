package modelbench

import (
	"context"
	"errors"
	"testing"
	"time"

	"kopos/internal/pipeline"
	"kopos/internal/pipeline/turndiag"
)

type captureRunner struct {
	cfg     pipeline.Config
	input   pipeline.Input
	outcome *pipeline.Outcome
	err     error
}

func (r *captureRunner) Run(_ context.Context, cfg pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.cfg = cfg
	r.input = input
	if r.err != nil {
		return nil, r.err
	}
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
	dispatch, err := PipelinePromptSender(runner, nil, "Duncan", pipeline.PresetBenchmark())(t.Context(), "provider/model", "hello", time.Second)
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
	dispatch, err := PipelinePromptSender(runner, nil, "Duncan", pipeline.PresetBenchmark())(t.Context(), "provider/model", "hello", time.Second)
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

// The sender must run the preset its caller chose, because the preset carries the authority of the
// surface that started the exercise. A sender that swapped in its own preset would run a dashboard
// control-channel exercise at the HTTP API's authority, or an HTTP exercise at Operator.
func TestPipelinePromptSender_RunsTheCallersPreset(t *testing.T) {
	for _, preset := range []pipeline.Config{pipeline.PresetBenchmark(), pipeline.PresetBenchmarkControlSurface()} {
		runner := &captureRunner{}
		if _, err := PipelinePromptSender(runner, nil, "Duncan", preset)(t.Context(), "provider/model", "hello", time.Second); err != nil {
			t.Fatalf("PipelinePromptSender: %v", err)
		}
		if runner.cfg.AuthorityMode != preset.AuthorityMode {
			t.Errorf("sender ran authority mode %v, want the caller's %v", runner.cfg.AuthorityMode, preset.AuthorityMode)
		}
		warm := &captureRunner{}
		_ = PipelineWarmupSender(warm, nil, "Duncan", preset)(t.Context(), "provider/model", time.Second)
		if warm.cfg.AuthorityMode != preset.AuthorityMode {
			t.Errorf("warmup ran authority mode %v, want the caller's %v", warm.cfg.AuthorityMode, preset.AuthorityMode)
		}
	}
}

// A failed turn must not kill the benchmark.
//
// The defect this encodes: Pipeline.Run returns a nil Outcome on every failure
// and carries the turn id in *turndiag.TurnError. The sender read
// outcome.TurnID before it checked err, so one failed turn (here, on arnold, a
// provider 500 after a length-truncated tool call) was a nil dereference that
// ended the whole exercise run at row 9 of 15. Every row after it was lost.
//
// The sender must also take the turn id from the error, not from its own
// pre-generated id, so phase timings are read for the turn the pipeline
// actually wrote.
func TestPipelinePromptSender_FailedTurnReturnsErrorWithPipelineTurnID(t *testing.T) {
	cause := errors.New("provider local-qwen returned 500")
	runner := &captureRunner{err: &turndiag.TurnError{SessionID: "s", TurnID: "pipeline-turn", Err: cause}}
	send := PipelinePromptSender(runner, nil, "bench", pipeline.PresetBenchmark())

	dispatch, err := send(context.Background(), "m", "hello", time.Second)

	if !errors.Is(err, cause) {
		t.Fatalf("err = %v, want the pipeline error passed through", err)
	}
	if dispatch.TurnID != "pipeline-turn" {
		t.Fatalf("dispatch.TurnID = %q, want the turn id the pipeline reported (pipeline-turn)", dispatch.TurnID)
	}
}
