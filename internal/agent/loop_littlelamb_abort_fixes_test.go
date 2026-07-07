package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/llm"
)

// TestLoop_LittleLambForcedCallPreservesDraft is the ABORT #2 / v1.3.9 regression
// guard: when the router (wrongly) forces a tool on a turn the model already answered
// CORRECTLY, the drafted answer must NOT be destroyed. Augment, don't replace — the
// correct answer stays on the assistant turn alongside the forced tool call, so one
// weak-model misclassification can never irreversibly ship a discarded correct answer.
func TestLoop_LittleLambForcedCallPreservesDraft(t *testing.T) {
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Simulate an OVER-FIRE: force a tool even though the draft already answered.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": `{"name":"recall_memory","arguments":{"query":"values"}}`,
		})
	}))
	defer sidecar.Close()

	mock := &requestCapturingCompleter{responses: []*llm.Response{{
		Content:      "The three values are ID=9300, region=us-west-2, salary=$500.",
		FinishReason: "stop",
	}}}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:        mock,
		Context:    NewContextBuilder(DefaultContextConfig()),
		LittleLamb: littlelamb.New(sidecar.URL, true),
	})

	session := NewSession("sess-preserve-draft", "agent-1", "TestBot")
	session.AddUserMessage("What were the three values I gave you?")
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	action, err := loop.think(context.Background(), session)
	if err != nil {
		t.Fatalf("think: %v", err)
	}
	if action != ActionAct {
		t.Fatalf("action = %v, want ActionAct (tool forced)", action)
	}
	last := session.Messages()[len(session.Messages())-1]
	if len(last.ToolCalls) != 1 {
		t.Fatalf("expected the forced tool call, got %+v", last.ToolCalls)
	}
	// The correct drafted answer must survive on the assistant turn (not blanked).
	if !strings.Contains(last.Content, "9300") {
		t.Fatalf("forced call DESTROYED the correct draft (v1.3.9 regression); assistant content = %q", last.Content)
	}
}

// TestLLTailSnippet is the ABORT #3 guard: recentConversation truncation must keep the
// TAIL (the answerable referent is usually most recent) and never emit invalid UTF-8
// by byte-slicing through a multibyte rune.
func TestLLTailSnippet(t *testing.T) {
	// Keeps the tail (the referent), marks the cut.
	long := strings.Repeat("x", 100) + " REFERENT-9300"
	got := llTailSnippet(long, 20)
	if !strings.Contains(got, "REFERENT-9300") {
		t.Fatalf("tail (referent) must be kept, got %q", got)
	}
	if !strings.HasPrefix(got, "…") {
		t.Fatalf("truncation must be marked, got %q", got)
	}
	// Multibyte at the cut boundary: output must be valid UTF-8, not orphaned bytes.
	multi := strings.Repeat("a", 30) + strings.Repeat("中", 10) // 中 = 3 bytes each
	out := llTailSnippet(multi, 16)                            // cut lands mid-rune
	if !utf8.ValidString(out) {
		t.Fatalf("llTailSnippet must yield valid UTF-8, got invalid bytes: %q", out)
	}
	// Short input is returned untouched.
	if s := llTailSnippet("short", 100); s != "short" {
		t.Fatalf("short input must be returned as-is, got %q", s)
	}
}

// TestRecentConversation_TailKeptForLongMessage proves a long message renders its most
// recent content (where "repeat the values I just gave" referents live), not its head.
func TestRecentConversation_TailKeptForLongMessage(t *testing.T) {
	longWithReferentAtEnd := strings.Repeat("preamble. ", 200) + "FINAL-VALUES: 9300, us-west-2"
	req := &llm.Request{Messages: []llm.Message{
		{Role: "user", Content: longWithReferentAtEnd},
		{Role: "user", Content: "repeat those values"},
	}}
	got := recentConversation(req)
	if !strings.Contains(got, "FINAL-VALUES: 9300") {
		t.Fatalf("recentConversation must keep the message tail (the referent), got:\n%s", got)
	}
	if !utf8.ValidString(got) {
		t.Fatal("recentConversation must be valid UTF-8")
	}
}
