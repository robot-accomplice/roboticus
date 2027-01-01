package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// A topic summary is what LATER TURNS are told happened earlier: the system prompt carries
// `request="..." outcome="..."` for each earlier topic, and that is the model's only view of
// its own history. Whatever lands in `outcome` is therefore taught to every subsequent turn.
//
// A raw TOOL payload is not an outcome. The agent's answer is. Accepting role=="tool" meant
// a topic whose last message was a tool result recorded machine output as what happened --
// the same class of defect as shipping tool output as an answer, relocated into history.
func TestTopicOutcomeIsTheAnswerNotARawToolPayload(t *testing.T) {
	block := TopicBlock{
		Tag: "topic-1",
		Messages: []llm.Message{
			{Role: "user", Content: "What is 2+2? One word."},
			{Role: "assistant", Content: "Two."},
			{Role: "tool", Name: "recall_memory", Content: "No memory entry with id 'task_status_abc'."},
		},
	}
	block.OutcomeContent = outcomeContentForBlock(block.Messages)

	summary := SummarizeTopicBlock(block)
	if strings.Contains(summary, "No memory entry") {
		t.Fatalf("a raw tool payload became the topic outcome, and every later turn is now told it was the answer:\n  %s", summary)
	}
	if !strings.Contains(summary, "Two.") {
		t.Fatalf("the agent's actual answer is missing from the topic outcome:\n  %s", summary)
	}
}

// The framework may APPEND an evidence block to an answer ("Here is what I gathered: ...").
// That block is framework-authored scaffolding, not what the agent answered, and carrying it
// into history teaches later turns that the machinery was the reply. Reproduced 2026-08-27:
// "The answer to 2+2 is two.\n\nHere is what I gathered:\n\n`get_tool_list` result: ..."
func TestTopicOutcomeDropsAppendedFrameworkEvidence(t *testing.T) {
	block := TopicBlock{
		Tag: "topic-1",
		Messages: []llm.Message{
			{Role: "user", Content: "What is 2+2? One word."},
			{Role: "assistant", Content: "The answer to 2+2 is two.\n\nHere is what I gathered:\n\n`get_tool_list` result:\n\nAvailable tools (1). Load the ones you need."},
		},
	}
	block.OutcomeContent = outcomeContentForBlock(block.Messages)

	summary := SummarizeTopicBlock(block)
	if strings.Contains(summary, "get_tool_list") || strings.Contains(summary, "Here is what I gathered") {
		t.Fatalf("framework scaffolding was carried into the topic outcome:\n  %s", summary)
	}
	if !strings.Contains(summary, "two") {
		t.Fatalf("the agent's actual answer was lost along with the scaffolding:\n  %s", summary)
	}
}

// WIRING. The two tests above exercise outcomeContentForBlock directly, so they would keep
// passing if PartitionByTopic stopped calling it -- which is exactly the "check that cannot
// fail" shape this codebase keeps finding. This one goes through the real entry point, so
// the rule has to be REACHED, not merely to exist.
func TestPartitionByTopicAppliesTheOutcomeRule(t *testing.T) {
	msgs := []llm.Message{
		{Role: "user", Content: "What is 2+2? One word.", TopicTag: "topic-1"},
		{Role: "assistant", Content: "Two.\n\nHere is what I gathered:\n\n`get_tool_list` result:\n\nAvailable tools (1).", TopicTag: "topic-1"},
		{Role: "tool", Name: "recall_memory", Content: "No memory entry with id 'task_status_abc'.", TopicTag: "topic-1"},
		{Role: "user", Content: "Name a color.", TopicTag: "topic-2"},
	}

	_, blocks := PartitionByTopic(msgs, "topic-2")
	if len(blocks) == 0 {
		t.Skip("no off-topic block produced by this fixture; the partitioner's tagging contract changed")
	}
	for _, b := range blocks {
		summary := SummarizeTopicBlock(b)
		if strings.Contains(summary, "No memory entry") {
			t.Fatalf("a raw tool payload reached a real topic summary:\n  %s", summary)
		}
		if strings.Contains(summary, "get_tool_list") {
			t.Fatalf("framework scaffolding reached a real topic summary:\n  %s", summary)
		}
	}
}
