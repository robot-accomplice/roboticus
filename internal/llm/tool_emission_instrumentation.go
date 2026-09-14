// Code organization: part of package llm. Tool-invocation RCA instrumentation
// (Rule 14) split out of service_complete.go by concern.

package llm

// maxMalformedEmissionSnippet bounds the assistant-content snippet recorded when a
// tool-call attempt cannot be parsed, so the RCA trail carries the offending bytes
// (Rule 17) without persisting an unbounded generation. Measured in runes, not bytes,
// so the snippet is never truncated mid-rune (local models are a known source of
// UTF-8-boundary corruption).
const maxMalformedEmissionSnippet = 512

// recordMalformedToolEmission records the raw tool-call parser-rejection signal: the
// model emitted inline tool-call markers, but neither the provider's native tool
// channel nor the text-fallback parser produced a usable call (malformed markup, or a
// provenance-redacted display/echo call). Before this, that outcome lived only in a
// zerolog line, so "the model tried to call a tool and we could not parse it" was NOT
// reconstructable from state.db — the single biggest RCA blind spot for tool
// invocation. Emitting a turn_diagnostic_event makes the malformed-emission RATE
// measurable from recorded state, which is the prerequisite for proving any
// tool-calling reliability change before/after (Rule 14/15/17).
//
// It fires at the service layer, BEFORE the agent-layer LittleLamb constrained
// backstop runs, so it counts the raw emission independent of whether a later tier
// rescues the turn — exactly the signal we want to drive down. Successful text
// recovery strips the markers from Content upstream (unmarshalResponse), so the
// marker-present + zero-tool-calls test isolates the unrecovered case cleanly.
func recordMalformedToolEmission(obs InferenceObserver, resp *Response, pm providerModel) {
	if obs == nil || resp == nil {
		return
	}
	if len(resp.ToolCalls) != 0 || !containsTextToolCallMarker(resp.Content) {
		return
	}
	snippet := resp.Content
	if r := []rune(snippet); len(r) > maxMalformedEmissionSnippet {
		snippet = string(r[:maxMalformedEmissionSnippet])
	}
	obs.RecordEvent("tool_call_recovery_blocked", "warning",
		"tool-call markers present but no call recovered",
		"The model tried to call a tool but produced markup the parser could not turn into a call, so nothing ran.",
		map[string]any{
			"provider":        pm.provider,
			"model":           pm.model,
			"content_len":     len(resp.Content),
			"content_snippet": snippet,
		},
	)
}
