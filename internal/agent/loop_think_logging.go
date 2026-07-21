// Code organization: part of package agent, split from loop_think.go by
// responsibility (turn-by-turn send/receive instrumentation) to honor the
// ~500-line cap.
package agent

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
)

// logThinkRequest emits the turn-by-turn send-side instrumentation.
//
// v1.0.6: turn-by-turn instrumentation. Pre-v1.0.6 these log
// lines existed at DEBUG level without content snippets, so an
// operator watching live `roboticus serve` couldn't see WHICH
// specific user message reached the model on a given turn.
// That made the empty-prompt bug (where the user's request was
// being silently dropped from the LLM context due to budget
// underflow) invisible from the operator's perspective until the
// behavioral soak surfaced it after months. Promoting these to
// INFO with truncated content snippets means an operator
// running serve can now grep "agent loop: send/recv" and
// reconstruct the exact request/response of every turn — which
// would have caught the empty-prompt bug on first reproduction.
//
// Snippet length cap: 200 chars on each end of the
// representative content. Keeps log volume sane while
// preserving enough text for operators to recognize the
// scenario.
func logThinkRequest(turn int, session *Session, req *llm.Request) {
	lastUserSnippet := lastRoleSnippet(req.Messages, "user", 200)
	lastSystemSnippet := lastRoleSnippet(req.Messages, "system", 100)
	log.Info().
		Int("turn", turn).
		Str("session", session.ID).
		Str("llm", routeForInferenceOutcome(req.Model, "", "")).
		Int("tools_in_request", len(req.Tools)).
		Int("messages", len(req.Messages)).
		Str("model", req.Model).
		Str("last_user", lastUserSnippet).
		Str("last_system_prefix", lastSystemSnippet).
		Str("system_head_digest", systemHeadDigest(req.Messages)).
		Msg("agent loop: sending LLM request")
}

// systemHeadDigest fingerprints msg[0]'s FIRST system message content (short sha256) so
// KV prefix-cache stability is provable from the log: a stable digest across turns of one
// session means the cacheable head is byte-identical; a changing digest localizes a cache
// buster to the head. last_system_prefix cannot answer this — it snips the LAST system
// message, the dynamic grounding tail, whose HMAC marker rotates every turn BY DESIGN
// (a 2026-07-17 misdiagnosis read that field as the prompt head and concluded the
// trust-boundary key rotated mid-session; it does not).
func systemHeadDigest(messages []llm.Message) string {
	for _, m := range messages {
		if m.Role == "system" {
			sum := sha256.Sum256([]byte(m.Content))
			return hex.EncodeToString(sum[:6])
		}
	}
	return ""
}

// logThinkResponse emits the turn-by-turn receive-side instrumentation.
func logThinkResponse(turn int, session *Session, route string, resp *llm.Response) {
	respSnippet := resp.Content
	if len(respSnippet) > 200 {
		respSnippet = respSnippet[:200] + "…"
	}
	log.Info().
		Int("turn", turn).
		Str("session", session.ID).
		Str("llm", route).
		Str("provider", resp.Provider).
		Int("tool_calls", len(resp.ToolCalls)).
		Int("content_len", len(resp.Content)).
		Str("finish_reason", resp.FinishReason).
		Str("model", resp.Model).
		Str("content_preview", respSnippet).
		Msg("agent loop: LLM response received")
}
