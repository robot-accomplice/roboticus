package daemon

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/session"
)

// The daemon prompt build must key the ## Tool Use discovery orders on whether the session's
// surface can widen. A frozen persona surface without request_tools cannot, so the orders name
// tools the model lacks and spend about 170 tokens of the 16k EA conversation floor. A frozen
// surface that declares request_tools may widen itself, so it keeps the orders.
func TestBuildContextSystemPrompt_DiscoveryFollowsWidenability(t *testing.T) {
	base := agent.PromptConfig{ToolNames: []string{"recall_memory", "email_send"}}

	cases := []struct {
		name          string
		frozen        []string
		wantDiscovery bool
	}{
		{name: "ranked surface", frozen: nil, wantDiscovery: true},
		{name: "frozen with request_tools", frozen: []string{"recall_memory", "request_tools"}, wantDiscovery: true},
		{name: "frozen without request_tools", frozen: []string{"recall_memory", "email_send"}, wantDiscovery: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := session.New("sess-frozen", "a", "Bot")
			sess.SetFrozenToolNames(tc.frozen)
			cfg, _, prompt, _ := buildContextSystemPrompt(context.Background(), nil, sess, base, nil, false)
			if cfg.ToolSurfaceCannotWiden == tc.wantDiscovery {
				t.Errorf("ToolSurfaceCannotWiden = %v, want %v", cfg.ToolSurfaceCannotWiden, !tc.wantDiscovery)
			}
			// The behavioral contract also names request_tools (as plumbing never to narrate), so
			// match the ## Tool Use discovery order itself.
			const discoveryOrder = "you MUST first call `search_capabilities`"
			if got := strings.Contains(prompt, discoveryOrder); got != tc.wantDiscovery {
				t.Errorf("prompt carries the discovery order = %v, want %v", got, tc.wantDiscovery)
			}
		})
	}
}
