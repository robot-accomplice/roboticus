package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// promptDivergence returns the first index at which cur stops repeating prev, or -1 when cur
// starts with every message of prev. It hashes the wire form, as recordPromptPrefix does.
func promptDivergence(prev, cur []llm.Message) int {
	digest := func(m llm.Message) [32]byte {
		b, _ := json.Marshal(m)
		return sha256.Sum256(b)
	}
	for i := range prev {
		if i >= len(cur) || digest(prev[i]) != digest(cur[i]) {
			return i
		}
	}
	return -1
}

// A turn whose evidence outgrows the input budget must not rewrite its own earlier steps on every
// call. The local server reuses its KV cache only up to the first changed message, so a rewrite
// near the user message re-reads the whole turn.
//
// Recorded (35B on llama.cpp, M4, 2026-12-06, bars task, turn 17934dde): once the evidence passed
// the budget, the oldest step was re-degraded on each call. Eight consecutive calls re-read about
// 17,600 tokens each (cache keep 0.26), about 100 s per call, so the turn hit its 1200 s cap and
// failed a task that the same model finished in 220 s on the run before.
//
// The rule held here: degradation may break the prefix when it runs, but it must leave enough
// room that the next calls append to it. Most calls of an overflowing turn must extend the
// previous call's prompt.
func TestBuildRequest_OverflowingTurnMostlyAppends(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt(strings.Repeat("system ", 400))

	sess := NewSession("evidence-prefix", "agent-id", "Test")
	sess.AddUserMessage("Find good bars near the hotel.")

	const steps = 40
	var prev []llm.Message
	overflowCalls, breaks := 0, 0
	for i := range steps {
		callID := fmt.Sprintf("call-%d", i)
		sess.AddAssistantMessage(fmt.Sprintf("Step %d: reading the next page.", i), []llm.ToolCall{{
			ID:       callID,
			Function: llm.ToolCallFunc{Name: "http_fetch", Arguments: `{"url":"https://example.test/p"}`},
		}})
		sess.AddToolResult(callID, "http_fetch", strings.Repeat(fmt.Sprintf("page%d ", i), 800), false)

		req := cb.BuildRequest(sess)
		degraded := messagesContain(req.Messages, "ran earlier in this turn")
		if prev != nil && degraded {
			overflowCalls++
			if at := promptDivergence(prev, req.Messages); at >= 0 {
				breaks++
			}
		}
		prev = req.Messages
	}

	if overflowCalls < 10 {
		t.Fatalf("the turn overflowed on only %d calls; the test no longer exercises degradation", overflowCalls)
	}
	// A third is generous: at the default low-water mark a break buys several appending calls.
	if breaks*3 > overflowCalls {
		t.Fatalf("%d of %d calls after the budget was reached rewrote the previous prompt; each rewrite re-reads the turn on a local server",
			breaks, overflowCalls)
	}
}
