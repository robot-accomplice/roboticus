package llm

import (
	"errors"
	"testing"

	"roboticus/internal/core"
)

// TestParseErrorResponseBody_ContextCapacity verifies that provider rejections
// caused by exceeding the model's context window are classified into the
// ErrContextCapacity sentinel, so the user-facing failure presenter can
// attribute the failure to its actual source instead of a generic LLM error.
func TestParseErrorResponseBody_ContextCapacity(t *testing.T) {
	c := &Client{provider: &Provider{Name: "deepseek"}}

	bodies := []string{
		`{"error":{"message":"This model's maximum context length is 65536 tokens. However, you requested 70000 tokens.","type":"invalid_request_error","code":"context_length_exceeded"}}`,
		`{"error":{"message":"input is too large for the context window"}}`,
		`{"error":{"message":"prompt has too many tokens"}}`,
	}
	for _, body := range bodies {
		err := c.parseErrorResponseBody(400, []byte(body))
		if !errors.Is(err, core.ErrContextCapacity) {
			t.Errorf("body %q: classified as %v, want ErrContextCapacity", body, err)
		}
	}

	// A plain 400 that is not capacity-related must NOT be misclassified.
	other := c.parseErrorResponseBody(400, []byte(`{"error":{"message":"invalid model name"}}`))
	if errors.Is(other, core.ErrContextCapacity) {
		t.Errorf("non-capacity 400 must not be classified as context capacity: %v", other)
	}
}
