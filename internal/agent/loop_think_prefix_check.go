package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"

	"kopos/internal/llm"
)

// recordPromptPrefix records, for every model call after the first in a turn, whether this
// call's messages extend the previous call's messages byte for byte (KOP-398). The local
// llama.cpp server reuses its KV cache only for an unchanged prefix; on a partial match it
// re-reads the prompt from the start, which cost 40-72 s per call on loyd. The event names the
// first message that changed and its context kind, so a cache miss is attributed from recorded
// state instead of a hand diff of stored requests. It covers messages only: tool schemas render
// ahead of them, and tools_in_request on the request log covers that part.
func (l *Loop) recordPromptPrefix(ctx context.Context, req *llm.Request) {
	if req == nil {
		return
	}
	digests := make([][32]byte, len(req.Messages))
	for i, m := range req.Messages {
		// The JSON tags keep only the fields the provider receives, so this hashes the wire form.
		b, _ := json.Marshal(m)
		digests[i] = sha256.Sum256(b)
	}
	prev := l.prevPromptDigests
	l.prevPromptDigests = digests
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
	}
	obs.RecordEvent("prompt_prefix_checked", "warn", "model call rewrote the previous call's prompt",
		"Recorded the first message at which this call's prompt differs from the previous call in this turn. The inference server re-reads the prompt from the start on such a change, so this names the cause of a slow call.",
		details)
}
