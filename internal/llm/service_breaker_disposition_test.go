package llm

import (
	"errors"
	"testing"

	"roboticus/internal/core"
)

// TestBreakerActionForError pins Defect C: a framework-authored contract error
// (an invalid_request WE built — tool_calls pairing, tool schema, tool_choice, a
// tool-use turn routed to a non-tool model, oversized context) must NOT count
// against the provider's circuit breaker. The provider is healthy and correctly
// rejected our malformed request; tripping its breaker sidelines a healthy/funded
// provider and cascades the identical guaranteed-400 down the fallback chain
// (RCA: a continuity answer lost to a moonshot 400 after deepseek's breaker
// tripped on framework 400s). Genuine provider-health failures still trip.
func TestBreakerActionForError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want breakerAction
	}{
		{"nil", nil, breakerRecordFailure},
		{"credit_exhausted", core.WrapError(core.ErrCreditExhausted, "provider deepseek", errors.New("Insufficient Balance")), breakerRecordCreditError},
		{"contract_invalid_request", errors.New(`provider deepseek returned 400: {"type":"invalid_request_error"}`), breakerSkipFrameworkError},
		{"contract_orphaned_toolcalls", errors.New(`provider moonshot returned 400: an assistant message with 'tool_calls' must be followed by tool messages responding to each 'tool_call_id'`), breakerSkipFrameworkError},
		{"contract_tool_unsupported", errors.New(`provider ollama returned 400: invalid template: tools are not supported by this model`), breakerSkipFrameworkError},
		{"contract_bad_cron_schema", errors.New(`provider openrouter returned 400: Invalid schema for function 'cron': function.parameters`), breakerSkipFrameworkError},
		{"contract_context_length", errors.New(`provider deepseek returned 400: maximum context length is 65536 tokens`), breakerSkipFrameworkError},
		// llama-server started without --mmproj answers 500 to an image part (live instance, 2026-12-07). The
		// request is what the route cannot take; the server is healthy.
		{"contract_image_unsupported", errors.New(`provider llama-cpp returned 500: {"error":{"code":500,"message":"image input is not supported - hint: if this is unexpected, you may need to provide the mmproj","type":"server_error"}}`), breakerSkipFrameworkError},
		{"provider_503", errors.New("provider x returned 503: server error"), breakerRecordFailure},
		{"provider_timeout", errors.New("context deadline exceeded awaiting headers"), breakerRecordFailure},
		{"unauthorized", core.WrapError(core.ErrUnauthorized, "provider y", errors.New("invalid api key")), breakerRecordFailure},
		{"network_unreachable", errors.New("dial tcp: connection refused"), breakerRecordFailure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := breakerActionForError(tc.err); got != tc.want {
				t.Fatalf("breakerActionForError(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}
