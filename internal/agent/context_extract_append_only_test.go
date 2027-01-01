package agent

import (
	"testing"

	"roboticus/internal/llm"
)

// KOP-398. An assistant message that only carries tool calls has empty content. Under
// StageSkeleton it was rendered as "[assistant message]", so a stage change inside a turn put
// new text into an old message and moved the prompt prefix. Empty content must stay empty: the
// tool calls are the message, and renderChunk keeps tool-call messages with empty content.
func TestCompact_EmptyToolCallContent_StaysEmptyAtEveryStage(t *testing.T) {
	cb := NewContextBuilder(ContextConfig{CharsPerToken: 4})
	m := llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunc{Name: "read_inbox", Arguments: `{}`}}}}
	for _, stage := range []CompactionStage{StageVerbatim, StageSelectiveTrim, StageSemanticCompress, StageTopicExtract, StageSkeleton} {
		if got := cb.compact(m, stage); got != "" {
			t.Fatalf("stage %v rendered empty tool-call content as %q", stage, got)
		}
	}
}
