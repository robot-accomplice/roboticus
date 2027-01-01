package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestPartitionByTopic_KeepsToolExchangeAtomicWhenAssistantIsOffTopic(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "current request", TopicTag: "current"},
		{
			Role:     "assistant",
			Content:  "",
			TopicTag: "older",
			ToolCalls: []llm.ToolCall{{
				ID:   "call-1",
				Type: "function",
				Function: llm.ToolCallFunc{
					Name:      "create_cron_job",
					Arguments: `{"name":"quiet ticker"}`,
				},
			}},
		},
		{Role: "tool", ToolCallID: "call-1", Name: "create_cron_job", Content: `{"status":"ok"}`},
		{Role: "assistant", Content: "done", TopicTag: "current"},
	}

	current, offTopic := PartitionByTopic(msgs, "current")

	for _, m := range current {
		if m.Role == "tool" && m.ToolCallID == "call-1" {
			t.Fatal("tool reply from off-topic exchange leaked into current-topic messages without its assistant tool-call")
		}
	}
	if len(offTopic) != 1 {
		t.Fatalf("off-topic blocks = %d, want 1", len(offTopic))
	}
	if len(offTopic[0].Messages) != 2 {
		t.Fatalf("off-topic tool exchange size = %d, want 2", len(offTopic[0].Messages))
	}
	if offTopic[0].Messages[0].Role != "assistant" || offTopic[0].Messages[1].Role != "tool" {
		t.Fatalf("off-topic exchange not preserved atomically: %#v", offTopic[0].Messages)
	}
}

func TestSummarizeTopicBlockIncludesOutcome(t *testing.T) {
	summary := SummarizeTopicBlock(TopicBlock{
		Tag:              "topic-8",
		FirstUserContent: "Pause that topic and count markdown files recursively in /Users/operator/code/roboticus/docs.",
		OutcomeContent:   "Count: 37 markdown files. Method: glob_files under /Users/operator/code/roboticus/docs.",
		Messages: []llm.Message{
			{Role: "user"},
			{Role: "assistant"},
		},
	})

	if !strings.Contains(summary, "count markdown files") {
		t.Fatalf("summary omitted request: %q", summary)
	}
	if !strings.Contains(summary, "37 markdown files") {
		t.Fatalf("summary omitted outcome: %q", summary)
	}
}
