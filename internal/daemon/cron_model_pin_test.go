package daemon

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/schedule"
)

type captureCronRunner struct {
	gotInput  pipeline.Input
	gotSource string
	gotJobID  string
}

func (r *captureCronRunner) Run(ctx context.Context, _ pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.gotInput = input
	r.gotSource, r.gotJobID = llm.CostSourceFromContext(ctx)
	return &pipeline.Outcome{SessionID: "s-cron", Content: "ok"}, nil
}

func TestExecuteCronJob_PinsModelDisablesFallbackAndTagsCostSource(t *testing.T) {
	runner := &captureCronRunner{}
	cfg := core.DefaultConfig()
	d := &Daemon{
		cfg:  &cfg,
		pipe: runner,
	}
	allowFallback := false
	job := &schedule.CronJob{
		ID:            "job-digest",
		Name:          "Morning Digest",
		AgentID:       "agent-1",
		PayloadJSON:   "Summarize overnight mail",
		Model:         "anthropic/claude-haiku",
		AllowFallback: &allowFallback,
	}
	if err := d.executeCronJob(context.Background(), job); err != nil {
		t.Fatalf("executeCronJob: %v", err)
	}
	if runner.gotInput.ModelOverride != "anthropic/claude-haiku" {
		t.Errorf("ModelOverride = %q, want anthropic/claude-haiku", runner.gotInput.ModelOverride)
	}
	if !runner.gotInput.NoEscalate {
		t.Errorf("NoEscalate = false, want true when AllowFallback=false")
	}
	if runner.gotSource != llm.CostSourceCron || runner.gotJobID != "job-digest" {
		t.Errorf("cost source = (%q, %q), want (%q, %q)", runner.gotSource, runner.gotJobID, llm.CostSourceCron, "job-digest")
	}
}
