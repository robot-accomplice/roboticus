// Code organization: part of package llm; single source of truth for the
// canonical finish-reason set and the per-format normalization map.
//
// Providers report stop/length/tool-use under different vocabularies (OpenAI
// "length"/"stop"/"tool_calls", Anthropic "max_tokens"/"end_turn"/"tool_use",
// Google "MAX_TOKENS"/"STOP"/...). Downstream scoring (see qualityFromResponse
// in quality_intent.go) keys on the OpenAI vocabulary, so a truncated Anthropic
// or Google response would silently miss the truncation penalty unless the raw
// reason is normalized at the unmarshal boundary. Normalize here, once.

package llm

import "strings"

// Canonical finish reasons. These are the ONLY values stored on Response.FinishReason
// and StreamChunk.FinishReason after unmarshalling, regardless of provider format.
const (
	FinishReasonStop       = "stop"
	FinishReasonLength     = "length"
	FinishReasonToolCalls  = "tool_calls"
	FinishReasonRepetition = "repetition"
)

// normalizeFinishReason maps a provider's raw finish/stop reason to the canonical
// set. Unknown or empty raw values are passed through unchanged (lowercased only
// for OpenAI passthrough is unnecessary; we preserve the raw token) so we never
// fabricate a reason we did not observe. The OpenAI vocabulary IS the canonical
// vocabulary, so OpenAI/OpenAI-Responses are passthrough.
func normalizeFinishReason(format APIFormat, raw string) string {
	r := strings.TrimSpace(raw)
	if r == "" {
		return ""
	}
	switch format {
	case FormatAnthropic:
		switch r {
		case "end_turn", "stop_sequence":
			return FinishReasonStop
		case "max_tokens":
			return FinishReasonLength
		case "tool_use":
			return FinishReasonToolCalls
		default:
			return r
		}
	case FormatGoogle:
		switch r {
		case "STOP":
			return FinishReasonStop
		case "MAX_TOKENS":
			return FinishReasonLength
		default:
			return r
		}
	default:
		// FormatOpenAI, FormatOpenAIResponses, FormatOllama (OpenAI-compatible
		// endpoint) already emit the canonical vocabulary.
		return r
	}
}
