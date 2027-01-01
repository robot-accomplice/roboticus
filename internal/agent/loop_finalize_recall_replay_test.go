package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// On 2026-12-05 (turn 4576f425) the turn hit its deadline with no answer, and the finalizer joined
// its last five tool results into the reply. The framework no longer writes the reply at all. Telegram showed the memory subsystem talking to
// itself: "Recalled output of recall_memory (tool_call_id ...)" headers and "recall_empty: no
// stored memory matched ..." lines. The tool outputs in testdata are the recorded bytes from
// tool_calls, in call order.
func TestFinalize_RecordedRecallLoopShipsNoRecallScaffold(t *testing.T) {
	calls := []struct{ id, name string }{
		{"b82567a4e9b446179628c65d", "recall_memory"},
		{"643abf59fc734eaaaf3e2fc0", "recall_memory"},
		{"f4eda60fd0e34ca09aa0c610", "recall_memory"},
		{"7e026f4afc644bacbf639e5f", "recall_memory"},
		{"41e12366bd1340b4b21a5240", "search_capabilities"},
	}
	var msgs []llm.Message
	for _, c := range calls {
		out, err := os.ReadFile(filepath.Join("testdata", "turn4576f425", c.id+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		msgs = append(msgs, llm.Message{Role: "tool", Name: c.name, ToolCallID: "call_" + c.id, Content: string(out)})
	}
	sess := NewSession("s", "a", "n")
	sess.SetMessages(append([]llm.Message{{Role: "user", Content: "What is my mentor's name?"}}, msgs...))

	// The model writes the reply from the record (requestFinalReply); the recall output is its input,
	// never the reply.
	const written = "I could not find your mentor's name in what I have stored."
	l, _ := finalReplyLoop(&llm.Response{Content: written})
	got := l.finalizeContent(context.Background(), sess)
	if got != written {
		t.Fatalf("reply = %q, want the model's own text", got)
	}

	for _, leak := range []string{"Recalled output of", "recall_empty", "tool_call_id", "recall id:", "No memory entry"} {
		if strings.Contains(got, leak) {
			t.Errorf("the reply carries recall scaffold %q:\n%s", leak, got)
		}
	}
	if strings.TrimSpace(got) == "" {
		t.Fatal("the reply is empty")
	}
}
