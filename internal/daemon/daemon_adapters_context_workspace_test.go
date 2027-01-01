package daemon

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/session"
)

// The model must be told the workspace its tools act in. A turn can narrow it
// (pipeline.Input.Workspace: each benchmark row gets its own), and a prompt that still named
// the run root would send the model's absolute paths to a directory its tools do not resolve
// against. The session carries the turn's workspace, so the prompt must follow the session.
func TestBuildContextSystemPrompt_StatesTheSessionWorkspace(t *testing.T) {
	base := agent.PromptConfig{Workspace: "/scratch/run"}

	sess := session.New("sess-ws", "a", "Bot")
	sess.Workspace = "/scratch/run/turn-0012-abc"
	cfg, _, _, tail := buildContextSystemPrompt(context.Background(), nil, sess, base, nil, false)
	if cfg.Workspace != sess.Workspace {
		t.Fatalf("prompt workspace = %q, want the session's %q", cfg.Workspace, sess.Workspace)
	}
	if !strings.Contains(tail, "- Workspace root: /scratch/run/turn-0012-abc\n") {
		t.Fatalf("dynamic tail does not state the turn workspace:\n%s", tail)
	}

	// A session without its own workspace keeps the configured one.
	plain := session.New("sess-plain", "a", "Bot")
	if cfg, _, _, _ := buildContextSystemPrompt(context.Background(), nil, plain, base, nil, false); cfg.Workspace != "/scratch/run" {
		t.Fatalf("prompt workspace = %q, want the configured %q", cfg.Workspace, "/scratch/run")
	}
}
