package agencyexec

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
)

type fakePipelineRunner struct {
	cfg        pipeline.Config
	input      pipeline.Input
	costSource string
	costJobID  string
	localOnly  bool
}

func (r *fakePipelineRunner) Run(ctx context.Context, cfg pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	r.cfg = cfg
	r.input = input
	r.costSource, r.costJobID = llm.CostSourceFromContext(ctx)
	r.localOnly = llm.LocalOnlyFromCtx(ctx)
	return &pipeline.Outcome{Content: "done"}, nil
}

// A read-only action class (observe/summarize/diagnose) must execute under a
// read-only tool surface so it cannot reach state-changing tools. RCA
// 2026-06-09: a 'summarize' approval spawned self-funding workflows via
// orchestrate-subagents/retry-task because execution kept the full tool surface.
func TestPipelineExecutor_ConfinesReadOnlyActionClassToReadOnlySurface(t *testing.T) {
	cases := []struct {
		actionClass  string
		wantReadOnly bool
	}{
		{"summarize", true},
		{"diagnose", true},
		{"observe", true},
		{"queue_scheduler_job", false},
	}
	for _, c := range cases {
		runner := &fakePipelineRunner{}
		executor := PipelineExecutor{Runner: runner, AgentID: "agency", AgentName: "Duncan"}
		_, err := executor.Execute(context.Background(),
			agency.CandidateAction{ID: "c1", Summary: "s", Scope: "tasks", ActionClass: c.actionClass},
			agency.Decision{CandidateID: "c1", Disposition: agency.DispositionExecuteAllowed, ActionClass: c.actionClass, Reason: "r"})
		if err != nil {
			t.Fatalf("Execute(%q): %v", c.actionClass, err)
		}
		if runner.input.ReadOnlyToolSurface != c.wantReadOnly {
			t.Errorf("action class %q: ReadOnlyToolSurface = %v, want %v",
				c.actionClass, runner.input.ReadOnlyToolSurface, c.wantReadOnly)
		}
	}
}

func TestPipelineExecutor_UsesCanonicalAgencyPipelinePreset(t *testing.T) {
	runner := &fakePipelineRunner{}
	executor := PipelineExecutor{
		Runner:    runner,
		AgentID:   "agent-1",
		AgentName: "Duncan",
	}

	outcome, err := executor.Execute(context.Background(), agency.CandidateAction{
		ID:           "candidate-1",
		Summary:      "Inspect missed scheduler jobs",
		Scope:        "scheduler",
		ActionClass:  "diagnose",
		EvidenceRefs: []string{"cron_run:missed"},
	}, agency.Decision{
		CandidateID:  "candidate-1",
		Disposition:  agency.DispositionExecuteAllowed,
		Reason:       "read-only action is allowed",
		EvidenceRefs: []string{"cron_run:missed"},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if outcome.Content != "done" {
		t.Fatalf("outcome = %#v", outcome)
	}
	if runner.cfg.ChannelLabel != "agency" {
		t.Fatalf("channel label = %q, want agency", runner.cfg.ChannelLabel)
	}
	if runner.cfg.AuthorityMode != pipeline.AuthoritySelfGen {
		t.Fatalf("authority mode = %v, want AuthoritySelfGen", runner.cfg.AuthorityMode)
	}
	if runner.cfg.SessionResolution != pipeline.SessionDedicated {
		t.Fatalf("session resolution = %v, want SessionDedicated", runner.cfg.SessionResolution)
	}
	if runner.input.Platform != "agency" || runner.input.SenderID != "agency" || runner.input.ChatID != "agency" {
		t.Fatalf("agency execution input identity not isolated: %#v", runner.input)
	}
	for _, want := range []string{
		"Autonomous agency action approved by runtime policy.",
		"Candidate: Inspect missed scheduler jobs",
		"Evidence refs:",
		"cron_run:missed",
	} {
		if !strings.Contains(runner.input.Content, want) {
			t.Fatalf("agency execution prompt missing %q: %q", want, runner.input.Content)
		}
	}
}

func TestPipelineExecutor_RejectsNonExecutableDisposition(t *testing.T) {
	runner := &fakePipelineRunner{}
	_, err := (PipelineExecutor{Runner: runner}).Execute(context.Background(), agency.CandidateAction{
		Summary:     "Send a status email",
		Scope:       "tasks",
		ActionClass: "send",
	}, agency.Decision{Disposition: agency.DispositionRequiresConfirmation})
	if err == nil {
		t.Fatal("expected non-executable disposition to fail")
	}
	if runner.input.Content != "" {
		t.Fatalf("pipeline was invoked for non-executable disposition: %#v", runner.input)
	}
}

func TestPipelineExecutor_DegradesToLocalWhenAgencyCloudBudgetIsZero(t *testing.T) {
	runner := &fakePipelineRunner{}
	executor := PipelineExecutor{
		Runner:          runner,
		AgencyConfig:    core.AgencyConfig{CloudTokenDailyLimit: 0},
		CloudModelRoute: true,
	}

	_, err := executor.Execute(context.Background(), agency.CandidateAction{
		ID:           "candidate-1",
		Summary:      "Summarize stale tasks",
		Scope:        "tasks",
		ActionClass:  "summarize",
		EvidenceRefs: []string{"task:stale"},
	}, agency.Decision{
		CandidateID:  "candidate-1",
		Disposition:  agency.DispositionExecuteAllowed,
		Reason:       "read-only action is allowed",
		EvidenceRefs: []string{"task:stale"},
	})
	// Educate, don't forbid: a zero cloud budget DEGRADES the autonomous turn to the
	// free local route instead of hard-blocking it. The turn still runs (no error,
	// pipeline invoked), routed local (PreferLocalModel forced true) so no cloud burn.
	if err != nil {
		t.Fatalf("zero cloud budget must degrade to local, not error: %v", err)
	}
	if runner.input.Content == "" {
		t.Fatal("pipeline should have been invoked (degraded to local), but was not")
	}
	if !runner.input.PreferLocalModel {
		t.Fatal("zero cloud budget must force PreferLocalModel (degrade to the free local route)")
	}
	if runner.costSource != llm.CostSourceAgency || runner.costJobID != "candidate-1" {
		t.Fatalf("cost source = (%q, %q), want (%q, %q)", runner.costSource, runner.costJobID, llm.CostSourceAgency, "candidate-1")
	}
	if !runner.localOnly {
		t.Fatal("zero cloud budget must attach llm.WithLocalOnly so local failures cannot fall back to paid cloud")
	}
}

func TestPipelineExecutor_AllowsCloudWithinPositiveBudget(t *testing.T) {
	runner := &fakePipelineRunner{}
	executor := PipelineExecutor{
		Runner:          runner,
		AgencyConfig:    core.AgencyConfig{CloudTokenDailyLimit: 50000, PreferLocalModel: true},
		CloudModelRoute: true,
	}
	_, err := executor.Execute(context.Background(), agency.CandidateAction{
		ID:          "candidate-2",
		Summary:     "Inspect task",
		Scope:       "tasks",
		ActionClass: "diagnose",
	}, agency.Decision{
		CandidateID: "candidate-2",
		Disposition: agency.DispositionExecuteAllowed,
		ActionClass: "diagnose",
		Reason:      "allowed",
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if runner.costSource != llm.CostSourceAgency || runner.costJobID != "candidate-2" {
		t.Fatalf("cost source = (%q, %q), want (%q, %q)", runner.costSource, runner.costJobID, llm.CostSourceAgency, "candidate-2")
	}
	if runner.localOnly {
		t.Fatal("positive cloud budget must not set WithLocalOnly (llm.Service enforces the cap)")
	}
}
