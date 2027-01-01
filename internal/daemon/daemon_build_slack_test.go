package daemon

import (
	"slices"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

func pendingAdvisories() int {
	bootAdvisoryQueue.Lock()
	defer bootAdvisoryQueue.Unlock()
	return len(bootAdvisoryQueue.pending)
}

// A Slack post speaks for the EA where other people see it. If the post and reaction tools are not
// in the gated set, the agent loop runs them without asking a person. With Slack off they must not
// be added: a gated name with no tool behind it only confuses the approval list.
func TestAppendSlackGatedTools_GatesPostAndReactionOnlyWhenSlackIsOn(t *testing.T) {
	cfg := &core.Config{}
	if got := appendSlackGatedTools(cfg, []string{"x"}); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("slack off: gated = %v", got)
	}

	cfg.Channels.Slack = &core.SlackConfig{Enabled: true}
	cfg.Approvals.Enabled = true
	got := appendSlackGatedTools(cfg, []string{agenttools.ToolSlackPostMessage})
	for _, name := range agenttools.SlackWriteTools {
		if n := countOf(got, name); n != 1 {
			t.Errorf("%s appears %d times in %v, want 1", name, n, got)
		}
	}
	for _, name := range []string{agenttools.ToolSlackJoinChannel, agenttools.ToolSlackOpenDM} {
		if slices.Contains(got, name) {
			t.Errorf("%s is RiskCaution and must not be gated: %v", name, got)
		}
	}
}

// With approvals disabled no person can approve a post, so every post is refused. The operator
// must learn that at boot, not from a silent Slack.
func TestAppendSlackGatedTools_AdvisesWhenApprovalsAreOff(t *testing.T) {
	cfg := &core.Config{}
	cfg.Channels.Slack = &core.SlackConfig{Enabled: true}

	cfg.Approvals.Enabled = true
	before := pendingAdvisories()
	appendSlackGatedTools(cfg, nil)
	if pendingAdvisories() != before {
		t.Fatal("advisory raised with approvals enabled")
	}

	cfg.Approvals.Enabled = false
	appendSlackGatedTools(cfg, nil)
	if pendingAdvisories() != before+1 {
		t.Fatal("no advisory with approvals disabled")
	}
	flushBootAdvisories()
}

func countOf(list []string, name string) int {
	n := 0
	for _, s := range list {
		if s == name {
			n++
		}
	}
	return n
}
