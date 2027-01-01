package agent

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// The catalog band lists the whole registry so the model can name a tool to request_tools. On a
// frozen surface without request_tools, no widen can happen (surfaceWidenAllowed): the model has
// no request_tools, and auto-hydrate is refused. The band then has no reader, and it tells the
// model to use a tool it does not have. On the 16k EA route (loyd turn 55eae076, 2026-11-26) it
// cost about 2,700 of a 12,288-token budget and was the reason the conversation floor was short.

func catalogMessages(req *llm.Request) int {
	n := 0
	for _, m := range req.Messages {
		if m.ContextKind == llm.ContextKindToolCatalog {
			n++
		}
	}
	return n
}

func catalogTurn(frozen []string) *llm.Request {
	cb := NewContextBuilder(DefaultContextConfig())
	cb.SetSystemPrompt("system")
	cb.SetToolCatalog("Tool catalog: additional tools you can load with request_tools(names):\n- web_search: search")
	sess := NewSession("cat-1", "agent-id", "Test")
	if frozen != nil {
		sess.SetFrozenToolNames(frozen)
		cb.SetFrozenToolNames(frozen)
	}
	sess.AddUserMessage("hello")
	return cb.BuildRequest(sess)
}

func TestBuildRequest_FrozenSurfaceWithoutRequestTools_OmitsCatalog(t *testing.T) {
	req := catalogTurn([]string{"read_inbox", "recall_memory"})
	if got := catalogMessages(req); got != 0 {
		t.Fatalf("catalog messages = %d, want 0: the surface cannot widen, so the catalog has no use and names a tool the model lacks", got)
	}
}

func TestBuildRequest_FrozenSurfaceWithRequestTools_KeepsCatalog(t *testing.T) {
	req := catalogTurn([]string{"read_inbox", agenttools.RequestToolsName})
	if got := catalogMessages(req); got != 1 {
		t.Fatalf("catalog messages = %d, want 1: request_tools on the frozen surface means the operator lets it widen", got)
	}
}

func TestBuildRequest_RankedSurface_KeepsCatalog(t *testing.T) {
	req := catalogTurn(nil)
	if got := catalogMessages(req); got != 1 {
		t.Fatalf("catalog messages = %d, want 1: a ranked surface recovers pruned tools through the catalog", got)
	}
}
