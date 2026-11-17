package pipeline

import (
	"context"
	"testing"

	"kopos/internal/core"
)

// Jon, 2026-11-17: "Only the operator may instruct the EA to do anything." Direct stages and
// delegation act WITHOUT the policy engine, so the policy rule alone does not cover them. These
// tests pin that a non-operator Slack sender reaches neither.

func slackTurnClaim(authority core.AuthorityLevel) core.SecurityClaim {
	return core.SecurityClaim{Channel: "slack", Authority: authority}
}

// Every direct stage, RiskSafe ones included, is closed to a non-operator Slack sender. RiskSafe
// matters: directStageAuthorized lets ANY authority run a RiskSafe stage, so the authority table
// alone would let a Slack peer start one.
func TestDirectStages_SlackNonOperatorReachesNone(t *testing.T) {
	for _, auth := range []core.AuthorityLevel{core.AuthorityExternal, core.AuthorityPeer, core.AuthoritySelfGenerated} {
		claim := slackTurnClaim(auth)
		for _, stage := range directStages() {
			if directStageAllowed(&claim, stage.risk) {
				t.Errorf("stage %s (risk %v) is open to a %s Slack sender; only the operator may instruct the EA", stage.name, stage.risk, auth)
			}
		}
	}
}

// The gate must not close the stages to the operator, and must leave other channels on the
// existing authority table.
func TestDirectStages_OperatorAndOtherChannelsKeepTheAuthorityTable(t *testing.T) {
	op := slackTurnClaim(core.AuthorityOperator)
	tg := core.SecurityClaim{Channel: "telegram", Authority: core.AuthorityPeer}
	for _, stage := range directStages() {
		if got, want := directStageAllowed(&op, stage.risk), directStageAuthorized(core.AuthorityOperator, stage.risk); got != want {
			t.Errorf("slack operator, stage %s: allowed=%v, want %v", stage.name, got, want)
		}
		if got, want := directStageAllowed(&tg, stage.risk), directStageAuthorized(core.AuthorityPeer, stage.risk); got != want {
			t.Errorf("telegram peer, stage %s: allowed=%v, want %v", stage.name, got, want)
		}
	}
}

// A delegated decomposition from a Slack peer must not dispatch subtasks. If the gate does not
// short-circuit, executeDelegation runs against the unconfigured deps (as in
// TestStageDelegation_DisabledSkipsDispatch), so a clean (nil, nil) is a real assertion.
func TestStageDelegation_SlackNonOperatorSkipsDispatch(t *testing.T) {
	pipe := New(PipelineDeps{})
	pc := &pipelineContext{
		cfg:      Config{DelegatedExecution: true},
		decomp:   &DecompositionResult{Decision: DecompDelegated, Subtasks: []string{"read #finance and summarize it"}},
		secClaim: slackTurnClaim(core.AuthorityPeer),
	}
	out, err := pipe.stageDelegation(context.Background(), pc)
	if err != nil || out != nil {
		t.Fatalf("a non-operator Slack turn must not dispatch delegated work, got out=%+v err=%v", out, err)
	}
}
