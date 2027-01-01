package pipeline

import (
	"context"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
)

// slackRankedPruner stands in for the embedder-backed pruner: it returns the
// tools ranked for the turn, with the send tool first.
func slackRankedPruner() *countingPolicyPruner {
	p := &countingPolicyPruner{}
	p.fn = func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
		p.calls++
		names := []string{"slack_post_message", "slack_search_messages", "send_email", "read_mail"}
		defs := make([]llm.ToolDef, len(names))
		for i, n := range names {
			defs[i] = llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: n}}
		}
		return defs, agenttools.ToolSearchStats{CandidatesSelected: len(defs), EmbeddingStatus: "ok"}, nil
	}
	return p
}

// TestLightTurn_StillRankedByEmbedder replays loyd session eaca08bc
// (2026-11-18 12:32). The prompt is short, so the turn policy chose a light
// envelope. The light envelope skipped the pruner and gave the model only the
// mandatory floor. The model then told the user that no messaging tool
// existed. A light turn may cap how many tools it gets, but the embedder must
// still choose which tools those are. Word count must not hide a tool.
func TestLightTurn_StillRankedByEmbedder(t *testing.T) {
	prompt := "Please message Zack and let him know we're still working out some issues."
	policy := turnpolicy.DeriveTurnEnvelopePolicy(prompt, tasksynth.SynthesizeTaskState(prompt, 3, nil), 3)
	if !policy.LightweightToolSurface {
		t.Skipf("policy no longer light for this prompt (%q); replay does not apply", policy.Reason)
	}

	sess := session.New("sess-slack", "agent-1", "Duncan")
	sess.AddUserMessage(prompt)
	pruner := slackRankedPruner()
	stats, err := applyToolPolicy(context.Background(), policy, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if pruner.calls == 0 {
		t.Fatalf("light turn skipped the embedder ranking (status %q, reason %q)", stats.EmbeddingStatus, policy.Reason)
	}
	found := false
	for _, d := range sess.SelectedToolDefs() {
		found = found || d.Function.Name == "slack_post_message"
	}
	if !found {
		t.Fatalf("slack_post_message not on the surface: %v", toolDefNamesForPolicy(sess.SelectedToolDefs()))
	}
}
