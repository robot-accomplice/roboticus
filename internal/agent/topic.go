package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"roboticus/internal/llm"
)

// --- Topic-Aware History Compression (Rust parity) ---

// TopicBlock is a contiguous group of off-topic messages to be summarized.
type TopicBlock struct {
	Tag              string
	Messages         []llm.Message
	FirstUserContent string
	OutcomeContent   string
}

type conversationChunk struct {
	Messages []llm.Message
}

// propagateTurnTopics returns a copy of messages in which each untagged user
// message inherits the topic tag of the assistant response it elicited (the next
// tagged message before the following user message). Topic classification runs
// during the assistant turn and is persisted only on the assistant message, so
// user messages are always untagged; without this back-fill PartitionByTopic
// (which treats untagged chunks as current-topic) can never isolate a stale user
// line. The input slice is never mutated (a copy is returned) because callers
// pass the session's live message slice. The trailing current-turn user message
// has no response yet and is intentionally left untagged (current-topic).
func propagateTurnTopics(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, len(messages))
	copy(out, messages)
	for i := range out {
		if out[i].Role != "user" || strings.TrimSpace(out[i].TopicTag) != "" {
			continue
		}
		for j := i + 1; j < len(out); j++ {
			if out[j].Role == "user" {
				break // turn boundary: the next user message starts a new turn
			}
			if tag := strings.TrimSpace(out[j].TopicTag); tag != "" {
				out[i].TopicTag = out[j].TopicTag
				break
			}
		}
	}
	return out
}

// PartitionByTopic splits messages into current-topic (kept in full) and
// off-topic blocks (summarized). Matches Rust's partition_by_topic().
//
// Messages without a TopicTag are treated as current-topic.
func PartitionByTopic(messages []llm.Message, currentTopic string) (currentMsgs []llm.Message, offTopicBlocks []TopicBlock) {
	if currentTopic == "" {
		return messages, nil
	}

	var currentBlock *TopicBlock
	for _, chunk := range chunkConversationMessages(messages) {
		tag := chunkTopicTag(chunk.Messages)
		isCurrent := tag == "" || tag == currentTopic

		if isCurrent {
			// Flush any accumulated off-topic block.
			if currentBlock != nil {
				offTopicBlocks = append(offTopicBlocks, *currentBlock)
				currentBlock = nil
			}
			currentMsgs = append(currentMsgs, chunk.Messages...)
		} else {
			// Accumulate into off-topic block.
			if currentBlock == nil || currentBlock.Tag != tag {
				if currentBlock != nil {
					offTopicBlocks = append(offTopicBlocks, *currentBlock)
				}
				currentBlock = &TopicBlock{Tag: tag}
			}
			currentBlock.Messages = append(currentBlock.Messages, chunk.Messages...)
			for _, m := range chunk.Messages {
				if m.Role == "user" && currentBlock.FirstUserContent == "" {
					currentBlock.FirstUserContent = m.Content
				}
			}
			if oc := outcomeContentForBlock(chunk.Messages); oc != "" {
				currentBlock.OutcomeContent = oc
			}
		}
	}
	if currentBlock != nil {
		offTopicBlocks = append(offTopicBlocks, *currentBlock)
	}

	return currentMsgs, offTopicBlocks
}

// SummarizeTopicBlock produces a compact summary for an off-topic message block.
// It preserves both the operator request and the assistant/tool outcome so
// compressed history retains current-session evidence instead of a question-only
// breadcrumb.
func SummarizeTopicBlock(block TopicBlock) string {
	request := topicSnippet(block.FirstUserContent)
	if request == "" {
		request = "(no user message)"
	}
	outcome := topicSnippet(block.OutcomeContent)
	if outcome == "" {
		return fmt.Sprintf("[Current-session earlier topic (%s, %d messages): request=%s]",
			block.Tag, len(block.Messages), marshalQuotedTopicField(request))
	}
	return fmt.Sprintf("[Current-session earlier topic (%s, %d messages): request=%s outcome=%s]",
		block.Tag, len(block.Messages), marshalQuotedTopicField(request), marshalQuotedTopicField(outcome))
}

func marshalQuotedTopicField(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// topicSnippetCap is the rune cap for request/outcome snippets in a topic-block
// summary.
const topicSnippetCap = 120

func topicSnippet(content string) string {
	snippet := strings.Join(strings.Fields(content), " ")
	return truncateRunes(snippet, topicSnippetCap, "")
}

func chunkConversationMessages(messages []llm.Message) []conversationChunk {
	if len(messages) == 0 {
		return nil
	}
	chunks := make([]conversationChunk, 0, len(messages))
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			callIDs := make(map[string]struct{}, len(msg.ToolCalls))
			for _, tc := range msg.ToolCalls {
				callIDs[tc.ID] = struct{}{}
			}
			chunk := conversationChunk{Messages: []llm.Message{msg}}
			for j := i + 1; j < len(messages); j++ {
				next := messages[j]
				if next.Role != "tool" {
					break
				}
				if _, ok := callIDs[next.ToolCallID]; !ok {
					break
				}
				chunk.Messages = append(chunk.Messages, next)
				i = j
			}
			chunks = append(chunks, chunk)
			continue
		}
		chunks = append(chunks, conversationChunk{Messages: []llm.Message{msg}})
	}
	return chunks
}

func chunkTopicTag(messages []llm.Message) string {
	for _, msg := range messages {
		if strings.TrimSpace(msg.TopicTag) != "" {
			return msg.TopicTag
		}
	}
	return ""
}

// frameworkEvidenceMarker opens the block the post-success recovery appended to an answer.
// It is framework-authored prose, not what the agent answered.
//
// PR 562 removed the last caller of that recovery, so new turns no longer carry the block.
// Stored sessions written before that still do, and their history is read back here, so the
// strip stays. TestTopicOutcomeDropsAppendedFrameworkEvidence pins the behaviour.
const frameworkEvidenceMarker = "Here is what I gathered:"

// outcomeContentForBlock returns what the agent ANSWERED in a topic block.
//
// A topic summary is what later turns are told happened earlier -- the system prompt carries
// request/outcome per topic, and that is the model's only view of its own history. Two things
// therefore must not reach it:
//
//   - A raw TOOL payload. This accepted role=="tool", so a block ending on a tool result
//     recorded machine output as the outcome, and every later turn was taught that the
//     machinery was the answer. That is how a memory-lookup miss became the recorded outcome
//     of "What is 2+2? One word." and the continuity slices collapsed.
//   - The framework's APPENDED evidence block. The answer is what the agent said; the
//     evidence appended after it is scaffolding, and carrying it forward teaches the model to
//     reproduce it.
//
// Both are dropped HERE, at the point history is written, rather than by changing what the
// user sees -- the augment path legitimately shows evidence to a reader, and a correct answer
// with evidence attached is still a correct answer to display.
func outcomeContentForBlock(msgs []llm.Message) string {
	outcome := ""
	for _, m := range msgs {
		if m.Role != "assistant" || strings.TrimSpace(m.Content) == "" {
			continue
		}
		outcome = m.Content
	}
	if i := strings.Index(outcome, frameworkEvidenceMarker); i >= 0 {
		outcome = strings.TrimSpace(outcome[:i])
	}
	return strings.TrimSpace(outcome)
}

// currentSittingStart returns the index of the first message of the current sitting: the message
// after the last one marked EarlierSitting. With no marked message the whole history is one sitting.
func currentSittingStart(messages []llm.Message) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].EarlierSitting {
			return i + 1
		}
	}
	return 0
}

// partitionEarlierSittingsByTopic splits only history from an earlier sitting by topic. Within the
// current sitting every exchange stays verbatim whatever its tag: the tag is a guess, and a wrong
// guess hid the reply the operator was asking about (live session 6c62d0d8, 2026-12-07).
// selectHistory still degrades the current sitting from its oldest end when the budget runs short.
func partitionEarlierSittingsByTopic(messages []llm.Message, currentTopic string) (current []llm.Message, offTopic []TopicBlock) {
	start := currentSittingStart(messages)
	earlierCurrent, offTopic := PartitionByTopic(messages[:start], currentTopic)
	return slices.Concat(earlierCurrent, messages[start:]), offTopic
}
