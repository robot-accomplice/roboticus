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
