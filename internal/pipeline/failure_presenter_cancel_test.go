package pipeline

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// A cancelled turn did not fail: something stopped it, for example a daemon restart that
// drained in-flight turns (loyd RCA, 2026-11-24). The llm layer returns context.Canceled
// as-is since 329de322, and older paths wrap it in ErrLLM. Both reached a generic
// "unexpected error" line, which blames the model or the request for a stop that neither
// caused. The message must name the cancellation and tell the operator to resend.
func TestUserVisibleFailureMessage_CancelledTurnSaysItWasStopped(t *testing.T) {
	for name, err := range map[string]error{
		"raw":            context.Canceled,
		"wrapped in llm": core.WrapError(core.ErrLLM, "all providers failed", fmt.Errorf("attempt: %w", context.Canceled)),
	} {
		t.Run(name, func(t *testing.T) {
			msg := UserVisibleFailureMessage(err)
			if !strings.Contains(msg, "stopped before it finished") {
				t.Fatalf("message = %q, want it to say the request was stopped", msg)
			}
			for _, wrong := range []string{"unexpected", "model error", "providers were unreachable"} {
				if strings.Contains(msg, wrong) {
					t.Fatalf("message = %q, must not claim %q for a cancellation", msg, wrong)
				}
			}
		})
	}
}
