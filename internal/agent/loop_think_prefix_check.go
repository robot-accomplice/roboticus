package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"unicode/utf8"

	"roboticus/internal/llm"
)

// recordPromptPrefix records, for every model call after the first in a turn, whether this
// call's messages extend the previous call's messages byte for byte (KOP-398). The local
// llama.cpp server reuses its KV cache only for an unchanged prefix; on a partial match it
// re-reads everything after the first changed message, which cost 40-72 s per call on loyd
// (measured again on the 35B, 2026-12-06: cache keep 0.26 meant 17,600 tokens and about 100 s
// re-read per call). The event names the
// first message that changed and its context kind, so a cache miss is attributed from recorded
// state instead of a hand diff of stored requests. It covers messages only: tool schemas render
// ahead of them, and tools_in_request on the request log covers that part.
func (l *Loop) recordPromptPrefix(ctx context.Context, req *llm.Request) {
	if req == nil {
		return
	}
	digests := make([][32]byte, len(req.Messages))
	heads := make([]string, len(req.Messages))
	for i, m := range req.Messages {
		// The JSON tags keep only the fields the provider receives, so this hashes the wire form.
		b, _ := json.Marshal(m)
		digests[i] = sha256.Sum256(b)
		heads[i] = messageHead(m.Content)
	}
	prev, prevHeads, prevTailFrom := l.prevPromptDigests, l.prevPromptHeads, l.prevPromptTailFrom
	l.prevPromptDigests, l.prevPromptHeads, l.prevPromptTailFrom = digests, heads, trailingOverlayFrom(req.Messages)
	if prev == nil {
		return
	}
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	divergedAt := -1
	for i := range prev {
		if i >= len(digests) || digests[i] != prev[i] {
			divergedAt = i
			break
		}
	}
	details := map[string]any{
		"previous_messages": len(prev),
		"messages":          len(digests),
		"append_only":       divergedAt < 0,
	}
	if divergedAt < 0 {
		obs.RecordEvent("prompt_prefix_checked", "info", "model call extends the previous call's prompt",
			"Recorded that this call's messages start with every message of the previous call in this turn, so the inference server can reuse its prompt cache.",
			details)
		return
	}
	details["diverged_at"] = divergedAt
	if divergedAt < len(req.Messages) {
		details["diverged_kind"] = req.Messages[divergedAt].ContextKind
		details["diverged_role"] = req.Messages[divergedAt].Role
		details["diverged_head"] = heads[divergedAt]
	}
	if divergedAt < len(prevHeads) {
		details["diverged_previous_head"] = prevHeads[divergedAt]
	}
	if divergedAt >= prevTailFrom {
		// Only the previous call's trailing overlay notes were replaced; they sit at the tail because
		// they change (placeOverlayNotes), and re-reading them is all this costs.
		details["tail_only"] = true
		obs.RecordEvent("prompt_prefix_checked", "info", "model call replaced only the previous call's trailing notes",
			"Recorded that this call keeps every message of the previous call except its trailing overlay notes, which change by design. The inference server re-reads only those notes.",
			details)
		return
	}
	obs.RecordEvent("prompt_prefix_checked", "warn", "model call rewrote the previous call's prompt",
		"Recorded the first message at which this call's prompt differs from the previous call in this turn. The inference server re-reads everything after that message on such a change, so this names the cause of a slow call.",
		details)
}

// prefixCheckHeadBytes bounds how much of a rewritten message the prefix check records. Enough to
// tell which note or step changed (several share a context kind), small enough that the event
// stays a pointer and not a copy of the prompt.
const prefixCheckHeadBytes = 120

// messageHead returns the first prefixCheckHeadBytes of content, cut on a rune boundary.
func messageHead(content string) string {
	if len(content) <= prefixCheckHeadBytes {
		return content
	}
	cut := prefixCheckHeadBytes
	for cut > 0 && !utf8.RuneStart(content[cut]) {
		cut--
	}
	return content[:cut]
}

// trailingOverlayFrom returns the index where the run of trailing overlay notes (continuation
// brief, output contract) starts, or len(msgs) when the request does not end in one.
func trailingOverlayFrom(msgs []llm.Message) int {
	i := len(msgs)
	for i > 0 && (msgs[i-1].ContextKind == llm.ContextKindReflection || msgs[i-1].ContextKind == llm.ContextKindExecutionOverlay) {
		i--
	}
	return i
}
