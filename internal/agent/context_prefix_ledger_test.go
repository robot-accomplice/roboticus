package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/compaction"
	"roboticus/internal/llm"
)

// WHY THESE TESTS EXIST. A local inference server reuses its saved prompt only up to the first byte
// that changed. Recorded on a live instance (2026-12-08, wire_prefix_checked): the first call of
// every new turn changed the prompt right after the system prompt, because this turn's retrieved
// memory, notes and topic summaries were rebuilt AHEAD of the whole history. Each new turn then
// re-read 12.7k-16.8k tokens (49-69 s). On a hybrid or sliding-window model any change before the
// server's last checkpoint costs the whole prompt, so the only fix that holds for every model is
// that a new request extends the previous one: what was sent stays as it was sent, and new context
// goes where the new turn starts.

// forgetPromptLedger drops a session's ledger entry so a test starts from no previous request.
func forgetPromptLedger(sessionID string) {
	promptLedgerMu.Lock()
	delete(promptLedger, sessionID)
	promptLedgerMu.Unlock()
}

func wireForm(t *testing.T, msgs []llm.Message) []string {
	t.Helper()
	out := make([]string, len(msgs))
	for i, m := range msgs {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = string(b)
	}
	return out
}

func ledgerBuilder(memory, grounding string) *ContextBuilder {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 100000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("You are a helpful assistant.")
	cb.SetMemory(memory)
	cb.SetDynamicGroundingTail(grounding)
	return cb
}

func freshLedgerSession(t *testing.T, id string) *Session {
	t.Helper()
	forgetPromptLedger(id)
	t.Cleanup(func() { forgetPromptLedger(id) })
	return NewSession(id, "agent-id", "Test")
}

func assertExtends(t *testing.T, prev, next *llm.Request) {
	t.Helper()
	keep := trailingOverlayFrom(prev.Messages)
	pw, nw := wireForm(t, prev.Messages[:keep]), wireForm(t, next.Messages)
	if len(nw) < len(pw) {
		t.Fatalf("the new request is shorter than what it must keep: %d < %d messages", len(nw), len(pw))
	}
	for i := range pw {
		if pw[i] != nw[i] {
			t.Fatalf("message %d changed, so the server re-reads from here:\n was %s\n now %s", i, pw[i], nw[i])
		}
	}
}

func indexOfContent(msgs []llm.Message, needle string) int {
	for i, m := range msgs {
		if strings.Contains(m.Content, needle) {
			return i
		}
	}
	return -1
}

// A new turn keeps the previous request byte for byte, and this turn's memory reaches the model
// where the turn starts, right before the new user message.
func TestPromptLedger_NewTurnExtendsThePreviousRequest(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-new-turn")
	turn1 := []llm.Message{{Role: "user", Content: "What is on today?"}}
	req1 := ledgerBuilder("[Active Memory] FACT-ONE", "grounding one").
		buildRequestFromMessages(sess, turn1, []string{"Answer in one line."})

	turn2 := append(append([]llm.Message{}, turn1...),
		llm.Message{Role: "assistant", Content: "A dentist visit at 10."},
		llm.Message{Role: "user", Content: "And tomorrow?"})
	req2 := ledgerBuilder("[Active Memory] FACT-TWO", "grounding two").
		buildRequestFromMessages(sess, turn2, []string{"Answer in one line."})

	assertExtends(t, req1, req2)
	answer, mem, user := indexOfContent(req2.Messages, "dentist"), indexOfContent(req2.Messages, "FACT-TWO"), indexOfContent(req2.Messages, "And tomorrow?")
	if mem < 0 || answer >= mem || mem >= user {
		t.Fatalf("this turn's memory must sit after the last answer and before the new question: answer=%d memory=%d user=%d", answer, mem, user)
	}
	if g := indexOfContent(req2.Messages, "grounding two"); g < 0 || g > user {
		t.Fatalf("this turn's grounding must reach the model before the new question: grounding=%d user=%d", g, user)
	}
}

// Calls inside one turn already extend each other; the ledger must keep that, not add frames.
func TestPromptLedger_CallInsideATurnExtendsWithoutAFrame(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-in-turn")
	call1 := []llm.Message{{Role: "user", Content: "Weather?"}}
	req1 := ledgerBuilder("[Active Memory] SAME", "grounding").buildRequestFromMessages(sess, call1, nil)
	call2 := append(append([]llm.Message{}, call1...),
		llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "weather", Arguments: "{}"}}}},
		llm.Message{Role: "tool", ToolCallID: "c1", Name: "weather", Content: "sunny"})
	req2 := ledgerBuilder("[Active Memory] SAME", "grounding").buildRequestFromMessages(sess, call2, nil)

	assertExtends(t, req1, req2)
	if n := strings.Count(strings.Join(wireForm(t, req2.Messages), ""), "[Active Memory] SAME"); n != 1 {
		t.Fatalf("unchanged memory must not be sent again inside the turn, found %d copies", n)
	}
}

// When the fixed head itself changes, nothing earlier can be kept: the request is built fresh, so
// the new system prompt is what the model reads.
func TestPromptLedger_RebuildsWhenTheSystemPromptChanges(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-new-prompt")
	turn1 := []llm.Message{{Role: "user", Content: "Hi"}}
	ledgerBuilder("[Active Memory] A", "g").buildRequestFromMessages(sess, turn1, nil)

	cb := ledgerBuilder("[Active Memory] B", "g")
	cb.SetSystemPrompt("You are a different assistant.")
	turn2 := append(append([]llm.Message{}, turn1...), llm.Message{Role: "assistant", Content: "Hello"}, llm.Message{Role: "user", Content: "Bye"})
	req2 := cb.buildRequestFromMessages(sess, turn2, nil)
	if req2.Messages[0].Content != "You are a different assistant." || indexOfContent(req2.Messages, "[Active Memory] A") >= 0 {
		t.Fatalf("a changed system prompt must rebuild the request from scratch: %v", wireForm(t, req2.Messages))
	}
}

// Keeping old context must never push the request past its budget: then the request is built
// fresh (compacted as usual) and the cost is one full re-read.
func TestPromptLedger_RebuildsWhenKeepingWouldExceedTheBudget(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-budget")
	turn1 := []llm.Message{{Role: "user", Content: "Read this."}}
	ledgerBuilder("[Active Memory] A", "g").buildRequestFromMessages(sess, turn1, nil)

	cb := ledgerBuilder("[Active Memory] B "+strings.Repeat("filler ", 4000), "g")
	cb.config.MaxTokens = 3000
	turn2 := append(append([]llm.Message{}, turn1...), llm.Message{Role: "assistant", Content: "Done"}, llm.Message{Role: "user", Content: "Next"})
	req2 := cb.buildRequestFromMessages(sess, turn2, nil)
	if indexOfContent(req2.Messages, "[Active Memory] A") >= 0 && cb.sumMessageTokens(req2.Messages) > req2.ContextBudget {
		t.Fatalf("the kept request exceeds its budget: %d > %d", cb.sumMessageTokens(req2.Messages), req2.ContextBudget)
	}
}

// The session store keeps only each turn's user message and final answer, so the next turn's
// history arrives without the tool calls and results the previous request held (recorded on the
// test copy, 2026-12-08: every turn boundary rebuilt with "history ... was edited"). The previous
// request must still be kept, tool steps and all, because the server holds exactly those bytes.
func TestPromptLedger_NewTurnKeepsTheToolStepsTheStoreDropped(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-dropped-steps")
	call := ledgerBuilder("[Active Memory] A", "g")
	call.SetTools([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "weather", Description: "d", Parameters: json.RawMessage(`{"type":"object"}`)}}})
	inTurn := []llm.Message{
		{Role: "user", Content: "Weather?"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunc{Name: "weather", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "c1", Name: "weather", Content: "SUNNY-EVIDENCE"},
	}
	req1 := call.buildRequestFromMessages(sess, inTurn, []string{"Answer now."})

	next := ledgerBuilder("[Active Memory] B", "g")
	next.SetTools(call.toolDefs)
	stored := []llm.Message{inTurn[0], {Role: "assistant", Content: "It is sunny."}, {Role: "user", Content: "And tomorrow?"}}
	req2 := next.buildRequestFromMessages(sess, stored, nil)

	assertExtends(t, req1, req2)
	if indexOfContent(req2.Messages, "It is sunny.") < 0 || indexOfContent(req2.Messages, "And tomorrow?") < 0 {
		t.Fatalf("the final answer and the new question must follow the kept request: %v", wireForm(t, req2.Messages))
	}
}

// RECORDED 2026-12-08 (prompt ledger, live instance): the second turn of a session was rebuilt with
// "the history the previous request holds was edited: message 1 differs: held system
// \"[Conversation Mode]...\", now assistant". The pipeline adds such notes to the session during a
// turn, and the store never keeps them, so the next turn's history does not have them. The ledger
// took every non-tool message as stored, rebuilt the request, and the new memory band went into the
// first message: the server read the prompt again from byte 18037 of 22096.
//
// A system message added during a turn is the turn's own, like a tool step: the next turn keeps the
// request as it was sent and does not expect the store to have it.
func TestPromptLedger_NewTurnKeepsTheTurnNotesTheStoreDropped(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-dropped-turn-notes")
	turn := NewSession("turn-1", "agent-id", "Test")
	turn.AddUserMessage("What time is it?")
	turn.AddSystemMessage("[Conversation Mode]\nReply briefly.")
	req1 := ledgerBuilder("", "g").buildRequestFromMessages(sess, turn.Messages(), nil)

	stored := NewSession("turn-2", "agent-id", "Test")
	stored.AddUserMessage("What time is it?")
	stored.AddAssistantMessage("It is 9:31.", nil)
	stored.AddUserMessage("Which tools can you use?")
	req2 := ledgerBuilder("[Active Memory] NEW-RECALL", "g").buildRequestFromMessages(sess, stored.Messages(), nil)

	assertExtends(t, req1, req2)
	mem, user := indexOfContent(req2.Messages, "NEW-RECALL"), indexOfContent(req2.Messages, "Which tools")
	if mem < indexOfContent(req2.Messages, "It is 9:31.") || mem > user {
		t.Fatalf("this turn's memory must go where the turn starts, not in front of the kept request: memory=%d user=%d", mem, user)
	}
}

// RECORDED 2026-12-17 (F8 replay of a live store copy, 194 turns): 90 turns rebuilt with "the
// history the previous request holds was edited: message 0 differs". The session reload holds the
// last 50 stored messages, so from the 51st message on, each turn's history loses its oldest
// message, and the whole request was read again. The server still holds the previous request, old
// message included, so keeping it is safe; the budget check bounds how long it grows.
func TestPromptLedger_NewTurnKeepsThePreviousRequestWhenTheReloadWindowSlides(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-window-slide")
	turn1 := []llm.Message{
		{Role: "user", Content: "OLDEST question"},
		{Role: "assistant", Content: "Oldest answer."},
		{Role: "user", Content: "Second question"},
	}
	req1 := ledgerBuilder("[Active Memory] A", "g").buildRequestFromMessages(sess, turn1, nil)

	// The reload window dropped the oldest message and added the answer and the new question.
	turn2 := []llm.Message{turn1[1], turn1[2], {Role: "assistant", Content: "Second answer."}, {Role: "user", Content: "Third question"}}
	req2 := ledgerBuilder("[Active Memory] B", "g").buildRequestFromMessages(sess, turn2, nil)

	assertExtends(t, req1, req2)
	if indexOfContent(req2.Messages, "Second answer.") < 0 || indexOfContent(req2.Messages, "Third question") < 0 {
		t.Fatalf("the new answer and question must follow the kept request: %v", wireForm(t, req2.Messages))
	}
}

// A window that holds none of the previous request's messages is a new conversation: rebuild.
func TestPromptLedger_RebuildsWhenTheWindowHoldsNoneOfThePreviousMessages(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-window-disjoint")
	ledgerBuilder("[Active Memory] A", "g").buildRequestFromMessages(sess, []llm.Message{{Role: "user", Content: "OLD-ONLY"}}, nil)
	req2 := ledgerBuilder("[Active Memory] B", "g").buildRequestFromMessages(sess, []llm.Message{{Role: "user", Content: "Fresh start"}}, nil)
	if indexOfContent(req2.Messages, "OLD-ONLY") >= 0 {
		t.Fatalf("a request was kept although the history holds none of its messages: %v", wireForm(t, req2.Messages))
	}
}

// RECORDED 2026-12-17 (F8 replay, with a retrieval band that changes each turn): the producer writes
// a new compaction digest after every turn, every consumed digest rebuilt the request, and the
// rebuilt request put the new memory ahead of the history. Prefix reuse fell from 51% without the
// digest to 1% with it. While the previous request can be kept, the new digest waits: the server
// already holds the older messages. The digest is used when the request is built fresh.
func TestPromptLedger_NewTurnKeepsThePreviousRequestWhenANewDigestArrives(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-digest-deferred")
	turn1 := []llm.Message{
		{Role: "user", Content: "First question"},
		{Role: "assistant", Content: "First answer."},
		{Role: "user", Content: "Second question"},
	}
	req1 := ledgerBuilder("[Active Memory] A", "g").buildRequestFromMessages(sess, turn1, nil)

	turn2 := append(append([]llm.Message{}, turn1...), llm.Message{Role: "assistant", Content: "Second answer."}, llm.Message{Role: "user", Content: "Third question"})
	cb := ledgerBuilder("[Active Memory] B", "g")
	cb.SetDigestProvider(digestOver(turn2, 2, "DIGEST-OF-OLDER-TURNS"))
	req2 := cb.buildRequestFromMessages(sess, turn2, nil)

	assertExtends(t, req1, req2)
	if indexOfContent(req2.Messages, "DIGEST-OF-OLDER-TURNS") >= 0 {
		t.Fatalf("a digest replaced history the server already holds: %v", wireForm(t, req2.Messages))
	}
}

// With no previous request to keep, the digest is used as before.
func TestPromptLedger_FreshBuildUsesTheDigest(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-digest-fresh")
	msgs := []llm.Message{
		{Role: "user", Content: "First question"},
		{Role: "assistant", Content: "First answer."},
		{Role: "user", Content: "Second question"},
	}
	cb := ledgerBuilder("[Active Memory] A", "g")
	cb.SetDigestProvider(digestOver(msgs, 2, "DIGEST-OF-OLDER-TURNS"))
	req := cb.buildRequestFromMessages(sess, msgs, nil)
	if indexOfContent(req.Messages, "DIGEST-OF-OLDER-TURNS") < 0 || indexOfContent(req.Messages, "First answer.") >= 0 {
		t.Fatalf("a fresh build must consume the digest: %v", wireForm(t, req.Messages))
	}
}

// digestOver returns a digest provider whose digest covers the first n messages of msgs.
func digestOver(msgs []llm.Message, n int, text string) func(string) ([]llm.Message, int, string, bool) {
	fp := compaction.MessageFingerprint(msgs[n-1])
	return func(string) ([]llm.Message, int, string, bool) {
		return []llm.Message{{Role: "system", Content: text}}, n, fp, true
	}
}

func TestPromptLedger_ReusesToolSupersetAcrossShrinkingTurns(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-tool-superset")
	toolA := llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: "read_file", Description: "read"}}
	toolB := llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: "forget_memory", Description: "forget"}}
	toolC := llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: "write_file", Description: "write"}}

	turn1 := []llm.Message{{Role: "user", Content: "Turn 1"}}
	cb1 := ledgerBuilder("[Active Memory] A", "g1")
	cb1.toolDefs = []llm.ToolDef{toolA, toolB}
	cb1.SetToolCatalog("catalog-without-A-B")
	req1 := cb1.buildRequestFromMessages(sess, turn1, nil)

	// Turn 2 selects only a subset (toolA) and shifts the complement toolCatalog.
	// Ledger must extend Turn 1's prefix and keep the superset [toolA, toolB] so KV cache stays warm.
	turn2 := append(append([]llm.Message{}, turn1...),
		llm.Message{Role: "assistant", Content: "Answer 1"},
		llm.Message{Role: "user", Content: "Turn 2"},
	)
	cb2 := ledgerBuilder("[Active Memory] B", "g2")
	cb2.toolDefs = []llm.ToolDef{toolA}
	cb2.SetToolCatalog("catalog-without-A")
	req2 := cb2.buildRequestFromMessages(sess, turn2, nil)

	assertExtends(t, req1, req2)
	if len(req2.Tools) != 2 {
		t.Fatalf("expected superset of 2 tools to be kept for KV cache stability, got %d", len(req2.Tools))
	}

	// Tools-off request (0 tools) must NOT re-attach previous tools.
	cbOff := ledgerBuilder("[Active Memory] B", "g2")
	cbOff.toolDefs = nil
	reqOff := cbOff.buildRequestFromMessages(sess, turn2, nil)
	if len(reqOff.Tools) != 0 {
		t.Fatalf("tools-off request must remain empty, got %d tools", len(reqOff.Tools))
	}

	// Re-establish superset, then Turn 3 requests a NEW tool (toolC) not in previous superset -> must rebuild with toolC.
	_ = cb1.buildRequestFromMessages(sess, turn1, nil)
	cb3 := ledgerBuilder("[Active Memory] C", "g3")
	cb3.toolDefs = []llm.ToolDef{toolA, toolC}
	cb3.SetToolCatalog("catalog-without-A-C")
	req3 := cb3.buildRequestFromMessages(sess, turn2, nil)
	if len(req3.Tools) != 2 || req3.Tools[1].Function.Name != "write_file" {
		t.Fatalf("new unseen tool must trigger rebuild with new tool, got %+v", req3.Tools)
	}
}

func TestAssembleRequest_LightTurnNoReasoning(t *testing.T) {
	sess := freshLedgerSession(t, "light-no-reasoning")
	sess.SetTurnEnvelopePolicy("light", "", "")
	sess.SetTaskVerificationHints("conversation", "simple", "", nil)

	cb := NewContextBuilder(DefaultContextConfig())
	req := cb.buildRequestFromMessages(sess, []llm.Message{{Role: "user", Content: "Thanks!"}}, nil)
	if !req.NoReasoning {
		t.Fatal("expected NoReasoning=true for light conversation turn when LightTurnNoReasoning is enabled")
	}

	// Task turn must still allow reasoning even if weight is light.
	sess.SetTaskVerificationHints("task", "simple", "", nil)
	reqTask := cb.buildRequestFromMessages(sess, []llm.Message{{Role: "user", Content: "Check logs"}}, nil)
	if reqTask.NoReasoning {
		t.Fatal("expected NoReasoning=false for task intent turn")
	}

	// Disabling LightTurnNoReasoning turns it off even on light conversation turns.
	sess.SetTaskVerificationHints("conversation", "simple", "", nil)
	cb.SetLightTurnNoReasoning(false)
	reqOff := cb.buildRequestFromMessages(sess, []llm.Message{{Role: "user", Content: "Thanks!"}}, nil)
	if reqOff.NoReasoning {
		t.Fatal("expected NoReasoning=false when LightTurnNoReasoning is disabled")
	}
}

// WHY THIS TEST EXISTS: Recorded on live Mac (2026-12-30), every 4-word follow-up voice turn grew
// the wire prompt by +4 messages and ~5 KB (~1,466 tokens) because a single changed retrieved band
// (ambient note or recall) caused extendPrevious to re-inject ALL retrieved bands including the
// unchanged Active Memory and Memory Index. Deduplicating per retrieved message digest keeps
// unchanged bands out of the delta while still injecting genuinely new or updated bands.
func TestPromptLedger_DeduplicatesUnchangedRetrievedBandsAcrossTurns(t *testing.T) {
	sess := freshLedgerSession(t, "ledger-dedup-retrieved")
	turn1 := []llm.Message{{Role: "user", Content: "Hello"}}
	cb1 := ledgerBuilder("[Active Memory] STABLE-MEMORY", "grounding one")
	cb1.SetMemoryIndex("[Memory Index] STABLE-INDEX")
	cb1.systemNotes = []string{"[Ambient] turn-1-note"}
	req1 := cb1.buildRequestFromMessages(sess, turn1, nil)

	turn2 := append(append([]llm.Message{}, turn1...),
		llm.Message{Role: "assistant", Content: "Hi there."},
		llm.Message{Role: "user", Content: "How are you?"})
	cb2 := ledgerBuilder("[Active Memory] STABLE-MEMORY", "grounding two")
	cb2.SetMemoryIndex("[Memory Index] STABLE-INDEX")
	cb2.systemNotes = []string{"[Ambient] turn-2-note"}
	req2 := cb2.buildRequestFromMessages(sess, turn2, nil)

	assertExtends(t, req1, req2)
	joined := strings.Join(wireForm(t, req2.Messages), "\n")
	if n := strings.Count(joined, "STABLE-MEMORY"); n != 1 {
		t.Fatalf("unchanged Active Memory was re-injected across turns: count=%d, want 1", n)
	}
	if n := strings.Count(joined, "STABLE-INDEX"); n != 1 {
		t.Fatalf("unchanged Memory Index was re-injected across turns: count=%d, want 1", n)
	}
	if n := strings.Count(joined, "turn-2-note"); n != 1 {
		t.Fatalf("changed ambient note must still be injected: count=%d, want 1", n)
	}
}
