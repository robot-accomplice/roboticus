package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// wireCapture records the exact request bodies a local client sends.
type wireCapture struct{ bodies [][]byte }

func (w *wireCapture) Do(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	w.bodies = append(w.bodies, body)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"id":"x","model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)),
	}, nil
}

// Within one ReAct turn, every prompt must start with the previous prompt, message for message.
// llama-server reuses its KV cache only for the longest common prefix, so a turn whose calls each
// move or drop a block re-prefills everything after that block on every call. Measured on a
// 21-call EA turn (2026-11-25): the grounding block moved from in front of the user message to
// the end at call 2, and the continuation brief plus grounding (~4.1k chars) formed a trailing
// message that the next call dropped, so each call re-read its whole tail.
//
// The grounding block carries "## Selected Tools", so it must also stay in front of the turn's
// user message on every call: the model reads the tool list before the task.
//
// The test sends each request through a real local client and compares the wire bytes, so it
// covers the system-message consolidation that local templates get.
func TestBuildRequest_PromptsWithinOneTurnAreAppendOnly(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	cb.SetDynamicGroundingTail("## Runtime Context\n- Local time: 2026-11-25T10:00:00Z\n## Selected Tools\n- web_search\n")
	// A think call of a ReAct turn offers its tools, so the client sends the tool history natively.
	// Without tools the client flattens the history into merged transcript lines, a different wire
	// shape from the one a tool-calling turn sends.
	cb.SetTools([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "web_search", Description: "search", Parameters: []byte(`{"type":"object","properties":{"q":{"type":"string"}}}`)}}})

	capture := &wireCapture{}
	client, err := llm.NewClientWithHTTP(&llm.Provider{Name: "local", URL: "http://local.test", Format: llm.FormatOpenAI, IsLocal: true}, capture)
	if err != nil {
		t.Fatal(err)
	}
	send := func(req *llm.Request) {
		t.Helper()
		if _, err := client.Complete(context.Background(), req); err != nil {
			t.Fatal(err)
		}
	}

	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("compare local and cloud models")
	exchange := func(id string) {
		sess.AddAssistantMessage("", []llm.ToolCall{{ID: id, Type: "function", Function: llm.ToolCallFunc{Name: "web_search", Arguments: `{"q":"x"}`}}})
		sess.AddToolResult(id, "web_search", "result "+id, false)
	}
	brief := []string{"Post-observation continuation mode: you are resuming execution."}

	send(cb.BuildRequest(sess)) // call 1: the user turn
	exchange("c1")
	send(cb.BuildRequestWithTrailingSystemOverlay(sess, brief)) // call 2: first continuation
	exchange("c2")
	send(cb.BuildRequestWithTrailingSystemOverlay(sess, brief))
	sess.AddSystemMessage("[Instruction reminder: Stay focused on the user's request.]")
	send(cb.BuildRequestWithTrailingSystemOverlay(sess, brief)) // the reminder lands in history
	exchange("c3")
	send(cb.BuildRequestWithTrailingSystemOverlay(sess, brief))

	var prev []json.RawMessage
	for call, body := range capture.bodies {
		var wire struct {
			Messages []json.RawMessage `json:"messages"`
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatalf("call %d: %v", call+1, err)
		}
		// The previous call's trailing brief is the one message a call may replace: the brief sits at
		// the tail because it changes within a turn (TestBuildRequest_ChangingBriefRewritesOnlyTheTail).
		if n := len(prev); n > 0 && strings.Contains(string(prev[n-1]), brief[0]) {
			prev = prev[:n-1]
		}
		for i := range prev {
			if i >= len(wire.Messages) || !bytes.Equal(prev[i], wire.Messages[i]) {
				got := "<missing>"
				if i < len(wire.Messages) {
					got = string(wire.Messages[i])
				}
				t.Fatalf("call %d does not start with call %d: message %d changed\nwas: %s\nnow: %s", call+1, call, i, prev[i], got)
			}
		}
		toolsAt, userAt := -1, -1
		for i, raw := range wire.Messages {
			s := string(raw)
			if toolsAt < 0 && strings.Contains(s, "## Selected Tools") {
				toolsAt = i
			}
			if userAt < 0 && strings.Contains(s, "compare local and cloud models") {
				userAt = i
			}
		}
		if toolsAt < 0 || toolsAt > userAt {
			t.Fatalf("call %d: Selected Tools (message %d) must come no later than the user message (%d)", call+1, toolsAt, userAt)
		}
		prev = wire.Messages
	}
	if len(capture.bodies) != 5 {
		t.Fatalf("sent %d requests, want 5", len(capture.bodies))
	}
}

// The loop's continuation brief changes from call to call by design: it alternates between the
// web-read and the generic instruction, and it carries each new open issue. Anchored after the first
// exchange, each change rewrote the turn from there on. Recorded on the 35B bars task (2026-12-07,
// turn ac9f7a5a): 8 of 18 calls rewrote message 9, a "REMAINING WORK" brief, and the eight tasks
// spent 837 s re-reading 174k tokens. The brief belongs at the tail, where a change costs only the
// brief and where "the tool results above" is true. The turn's own messages must never move.
func TestBuildRequest_ChangingBriefRewritesOnlyTheTail(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("find bars near the hotel")

	var prev []llm.Message
	for i, brief := range []string{"REMAINING WORK web", "OPEN ISSUES x\nREMAINING WORK generic", "REMAINING WORK web", "REMAINING WORK generic"} {
		id := string(rune('a' + i))
		sess.AddAssistantMessage("", []llm.ToolCall{{ID: id, Type: "function", Function: llm.ToolCallFunc{Name: "http_fetch", Arguments: `{}`}}})
		sess.AddToolResult(id, "http_fetch", "page "+id, false)
		msgs := cb.BuildRequestWithTrailingSystemOverlay(sess, []string{brief}).Messages

		if last := msgs[len(msgs)-1]; last.Content != brief {
			t.Fatalf("call %d: the brief must be the last message; last is %s %.60q", i+1, last.Role, last.Content)
		}
		if prev != nil {
			kept := prev[:len(prev)-1] // everything but the previous call's brief
			if at := promptDivergence(kept, msgs); at >= 0 {
				t.Fatalf("call %d rewrote message %d (%s %.60q); only the trailing brief may change", i+1, at, prev[at].ContextKind, prev[at].Content)
			}
		}
		prev = msgs
	}
}

// Inside a ReAct turn the output-contract note stays the LAST message, the position the replay
// measured (web_chat_stream_liveness 3/10 -> 10/10). The continuation brief goes right before it:
// it changes within the turn, so it belongs at the tail too.
func TestBuildRequest_OutputContractNoteStaysLastInsideReActTurn(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	sess := NewSession("s1", "agent-id", "Test")
	sess.AddUserMessage("Reply in one short sentence that includes the phrase web stream lifecycle ok.")
	sess.SetOutputContractNote("[Output contract for this reply]\n- Include this exact phrase, word for word: web stream lifecycle ok")
	for _, id := range []string{"c1", "c2"} {
		sess.AddAssistantMessage("", []llm.ToolCall{{ID: id, Type: "function", Function: llm.ToolCallFunc{Name: "web_search", Arguments: `{"q":"x"}`}}})
		sess.AddToolResult(id, "web_search", "result "+id, false)
	}

	req := cb.BuildRequestWithTrailingSystemOverlay(sess, []string{"[continuation brief]"})
	msgs := req.Messages
	if last := msgs[len(msgs)-1]; !strings.Contains(last.Content, "[Output contract for this reply]") {
		t.Fatalf("the contract note must be the last message; last is %s: %.80q", last.Role, last.Content)
	}
	briefAt, secondCallAt := -1, -1
	for i, m := range msgs {
		if m.Content == "[continuation brief]" {
			briefAt = i
		}
		for _, tc := range m.ToolCalls {
			if tc.ID == "c2" {
				secondCallAt = i
			}
		}
	}
	if briefAt != len(msgs)-2 || secondCallAt < 0 || briefAt < secondCallAt {
		t.Fatalf("the brief (idx %d of %d) must come after the turn's exchanges (second call idx %d) and right before the contract note", briefAt, len(msgs), secondCallAt)
	}
}
