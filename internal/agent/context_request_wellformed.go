// Code organization: part of package agent, split from context_request_assembly.go (~500-line cap).
//
// This file holds the WELL-FORMEDNESS invariant on an assembled request: whatever the selection and
// trimming above decided to keep, what leaves here must satisfy the tool-call/result pairing
// contract every provider enforces. It is separate from assembly because it judges the RESULT of
// assembly rather than participating in it.
package agent

import "roboticus/internal/llm"

// dropOrphanedToolCalls enforces the tool-call/result pairing contract on an assembled request: a
// tool_call with no result, or a result with no call, is removed before the request is sent.
//
// WHY IT EXISTS (recorded, release soak 2026-08-15, battery stage). Providers reject the whole
// request when the pairing is broken, and moonshot did, six times in one run across three tools:
//
//	400: "an assistant message with 'tool_calls' must be followed by tool messages responding to
//	each 'tool_call_id'. The following tool_call_ids did not have response messages: request_tools:5"
//
// Every occurrence was immediately preceded by "current-turn evidence exceeded the input budget;
// degraded the OLDEST steps". chunkConversationMessages pairs a call with its results, but only
// CONTIGUOUS ones -- it stops at the first non-tool message -- so a non-adjacent result lands in its
// own chunk and budget trimming can drop that chunk while keeping the message that called it.
//
// It is enforced HERE, on the finished list, rather than only at chunk time, because chunking is one
// of several ways the pair comes apart (a result that was never recorded is another) and because
// this is the last point before the request leaves. The framework already knew it was at fault --
// service_attempt.go logs "framework contract error (invalid request the framework built)" -- so the
// missing piece was never detection, it was an invariant nothing enforced.
//
// It presented as PROVIDER FLAKINESS: every soak scenario still passed, because the framework falls
// back to another provider and recovers, and DeepSeek tolerates the malformed shape that moonshot
// refuses. Only a log finding caught it, and only on the runs where evidence grew large enough.
//
// An assistant message keeps its answered calls and loses only the unanswered ones: the answered
// work is real evidence the turn still needs. Prose is never dropped -- an assistant message whose
// calls are all orphaned survives as text.
func dropOrphanedToolCalls(messages []llm.Message) []llm.Message {
	answered := make(map[string]struct{}, len(messages))
	called := make(map[string]struct{}, len(messages))
	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID != "" {
			answered[m.ToolCallID] = struct{}{}
		}
		for _, tc := range m.ToolCalls {
			called[tc.ID] = struct{}{}
		}
	}

	out := make([]llm.Message, 0, len(messages))
	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID != "" {
			if _, ok := called[m.ToolCallID]; !ok {
				continue // a result whose call did not survive is equally invalid
			}
			out = append(out, m)
			continue
		}
		if len(m.ToolCalls) > 0 {
			kept := make([]llm.ToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				if _, ok := answered[tc.ID]; ok {
					kept = append(kept, tc)
				}
			}
			if len(kept) != len(m.ToolCalls) {
				m.ToolCalls = kept
			}
		}
		out = append(out, m)
	}
	return out
}
