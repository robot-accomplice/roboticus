package daemon

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/schedule"
)

// The durable worker's executor is the scheduled run path. It must hand the pipeline the job's
// creator authority; without it the run resolves through PresetCron to an uncapped SelfGenerated.
func TestExecuteCronJob_PassesCreatorAuthority(t *testing.T) {
	cfg := core.DefaultConfig()
	runner := &daemonStubRunner{}
	d := &Daemon{cfg: &cfg, pipe: runner}

	job := &schedule.CronJob{ID: "cj-1", Name: "peer-job", AgentID: "a1", PayloadJSON: `{"task":"x"}`, CreatorAuthority: core.AuthorityPeer}
	if err := d.executeCronJob(context.Background(), job); err != nil {
		t.Fatalf("executeCronJob: %v", err)
	}
	if len(runner.inputs) != 1 {
		t.Fatalf("pipeline ran %d times, want 1", len(runner.inputs))
	}
	got := runner.inputs[0].CronCreatorAuthority
	if got == nil || *got != core.AuthorityPeer {
		t.Fatalf("scheduled run passed creator authority %v; want Peer", got)
	}
}
