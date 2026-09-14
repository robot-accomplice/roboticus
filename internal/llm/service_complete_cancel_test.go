package llm

// Code organization: test file split by responsibility (~500-line cap).

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// A cancelled caller must not be classified as a provider failure.
//
// Seen at the end of a real benchmark run, printed at ERROR straight into the results table:
//
//	all LLM providers failed error="network error: request failed:
//	Post \"https://openrouter.ai/api/v1/chat/completions\": context canceled"
//
// Shutdown, Ctrl-C and a finished run all cancel in-flight requests. Reporting that as a provider
// failure is wrong twice: no provider failed, and it recorded a TERMINAL INFERENCE FAILURE, which
// puts shutdown noise into the recorded state that later analysis counts as real failures.
// Diagnosing from recorded state only works while the record means what it says.
//
// The wrapped case is the one that actually occurred: the cancellation reached this code inside a
// transport error, so a bare == comparison would have missed it.
func TestCallerCancelled_ClassifiesShutdownApartFromFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"bare cancellation", context.Canceled, true},
		{"cancellation wrapped by the transport, as observed",
			fmt.Errorf("network error: request failed: Post %q: %w", "https://openrouter.ai/api/v1/chat/completions", context.Canceled), true},
		{"a real transport failure stays a failure", errors.New("connection refused"), false},
		{"a deadline is a real failure: nobody cancelled, it ran out of time",
			context.DeadlineExceeded, false},
		{"no error at all", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := callerCancelled(tc.err); got != tc.want {
				t.Fatalf("callerCancelled(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
