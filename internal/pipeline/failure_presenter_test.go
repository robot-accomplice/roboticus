package pipeline

import (
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestUserVisibleFailureMessage_GuardExhaustedIsPlainAndSanitized(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"inference failed",
		fmt.Errorf("%w: after bounded retries, last reason: scheduler inventory follow-up introduced identifiers not present in observed prior inventory", core.ErrGuardExhausted),
	)

	msg := UserVisibleFailureMessage(err)
	if !strings.Contains(msg, "runtime guard") {
		t.Fatalf("message = %q, want runtime guard explanation", msg)
	}
	for _, leaked := range []string{
		"guard retries exhausted",
		"scheduler inventory follow-up",
		"bounded retries",
	} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("message leaked raw guard detail %q: %q", leaked, msg)
		}
	}
}

func TestUserVisibleFailureMessage_ToolCallHistoryIsPlainAndSanitized(t *testing.T) {
	err := core.WrapError(
		core.ErrLLM,
		"all providers failed",
		fmt.Errorf(`provider moonshot returned 400: {"error":{"message":"Invalid request: an assistant message with 'tool_calls' must be followed by tool messages responding to each 'tool_call_id'. The following tool_call_ids did not have response messages: glob_files:2"}}`),
	)

	msg := UserVisibleFailureMessage(err)
	if !strings.Contains(msg, "internal tool-call transcript error") {
		t.Fatalf("message = %q, want tool-call transcript explanation", msg)
	}
	for _, leaked := range []string{
		"glob_files:2",
		"tool_call_id",
		"provider moonshot",
		"Invalid request",
	} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("message leaked raw provider detail %q: %q", leaked, msg)
		}
	}
}

func TestUserVisibleFailureMessage_ExternalDependencyCategories(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "credit",
			err:  core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrCreditExhausted, "insufficient credits")),
			want: "exhausted credits",
		},
		{
			name: "rate_limit",
			err:  core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrRateLimited, "too many requests")),
			want: "rate-limited",
		},
		{
			name: "auth",
			err:  core.WrapError(core.ErrLLM, "all providers failed", core.NewError(core.ErrUnauthorized, "bad key")),
			want: "rejected authentication",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg := UserVisibleFailureMessage(tt.err)
			if !strings.Contains(msg, tt.want) {
				t.Fatalf("message = %q, want %q", msg, tt.want)
			}
		})
	}
}
