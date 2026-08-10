package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestPriorFailedSourceCount_MatchesNormalizedWebSource(t *testing.T) {
	session := NewSession("s", "a", "Bot")
	session.SetPriorFailedSources(map[string]int{
		"https://www.meteoswiss.admin.ch/springfield.html": 2,
	})

	// A trailing-slash variant of the same URL must resolve to the same count.
	if got := priorFailedSourceCount(session, "http_fetch", `{"url":"https://www.meteoswiss.admin.ch/springfield.html/"}`); got != 2 {
		t.Errorf("normalized web source count = %d, want 2", got)
	}
	// A different URL has no prior failures.
	if got := priorFailedSourceCount(session, "http_fetch", `{"url":"https://www.meteoswiss.admin.ch/springfield/1217.html"}`); got != 0 {
		t.Errorf("unrelated URL count = %d, want 0", got)
	}
	// A non-web tool never carries a web-source count.
	if got := priorFailedSourceCount(session, "read_file", `{"path":"/x"}`); got != 0 {
		t.Errorf("non-web tool count = %d, want 0", got)
	}
}

func TestPriorFailedSourceCount_NoPriorState(t *testing.T) {
	session := NewSession("s", "a", "Bot")
	if got := priorFailedSourceCount(session, "http_fetch", `{"url":"https://x/y"}`); got != 0 {
		t.Errorf("count with no prior state = %d, want 0", got)
	}
}

// A web source that already failed permanently in earlier turns must be
// suppressed on its first re-attempt this turn — the per-turn ReAct loop is
// otherwise blind to cross-turn repeats.
func TestLoop_SuppressesCrossTurnFailedWebSource(t *testing.T) {
	const url = "https://www.meteoswiss.admin.ch/springfield.html"
	webCall := llm.ToolCall{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "http_fetch",
			Arguments: `{"url":"` + url + `"}`,
		},
	}
	mock := &mockCompleter{responses: []*llm.Response{
		{Content: "checking the page", ToolCalls: []llm.ToolCall{webCall}},
		{Content: "Sorry, that page isn't reachable; let me know how else I can help."},
	}}

	fetch := &namedTestTool{name: "http_fetch"}
	reg := NewToolRegistry()
	reg.Register(fetch)

	loop := NewLoop(LoopConfig{MaxTurns: 5, IdleThreshold: 3, LoopWindow: 3}, LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("what's the weather at home?")
	session.SetPriorFailedSources(map[string]int{url: 2})

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if fetch.calls != 0 {
		t.Errorf("web tool was executed %d times; a cross-turn permanently-failed source must be suppressed before execution", fetch.calls)
	}

	var suppressed bool
	for _, m := range session.Messages() {
		if m.Role == "tool" && strings.Contains(strings.ToLower(m.Content), "suppressed") {
			suppressed = true
		}
	}
	if !suppressed {
		t.Error("expected a suppressed tool result for the cross-turn failed source")
	}
}
