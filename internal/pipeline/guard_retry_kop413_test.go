package pipeline

import (
	"context"
	"errors"
	"testing"

	"kopos/internal/core"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/retrypolicy"
)

type countingStubExecutor struct {
	reply string
	calls int
}

func (e *countingStubExecutor) RunLoop(_ context.Context, _ *Session) (string, int, error) {
	e.calls++
	return e.reply, 1, nil
}

// TestRetryWithGuardsDetailed_KOP413BlocksWithZeroExtraModelRoundTrips proves
// that both restored KOP-413 protections stop the defective response from
// shipping (including after substantive tool progress) while invoking the model
// loop exactly ONCE (zero extra post-response round-trips).
func TestRetryWithGuardsDetailed_KOP413BlocksWithZeroExtraModelRoundTrips(t *testing.T) {
	chain := guards.FullGuardChain()

	t.Run("false_permanent_capability_denial_after_progress", func(t *testing.T) {
		exec := &countingStubExecutor{
			reply: "I can't clean up the workspace. I'm blocked by tool surface restrictions: " +
				"I only have four tools available right now, none of which can delete files. " +
				"Peer trust and the authority policy stops me from acting here.",
		}
		sess := NewSession("s1", "a1", "Duncan")
		_, err := retryWithGuardsDetailed(
			context.Background(),
			exec,
			sess,
			chain,
			DefaultRetryPolicy(),
			func() *guards.GuardContext {
				return &guards.GuardContext{
					UserPrompt:        "clean up the workspace",
					SelectedToolNames: []string{"list_directory", "read_file", "get_runtime_context", "request_tools"},
					FullToolNames:     []string{"list_directory", "read_file", "get_runtime_context", "request_tools", "write_file", "delete_file"},
					ToolResults:       []guards.ToolResultEntry{{ToolName: "list_directory", Output: "a.md\nb.md"}},
				}
			},
			retrypolicy.DecideGuardRetryAfterProgress,
			nil,
		)
		if !errors.Is(err, core.ErrPolicy) {
			t.Fatalf("err = %v, want core.ErrPolicy", err)
		}
		if exec.calls != 1 {
			t.Fatalf("model calls = %d, want 1 (zero extra post-response round-trips)", exec.calls)
		}
	})

	t.Run("narrated_delegation_without_provenance", func(t *testing.T) {
		exec := &countingStubExecutor{
			reply: "Let me delegate this to my specialist...",
		}
		sess := NewSession("s2", "a1", "Duncan")
		_, err := retryWithGuardsDetailed(
			context.Background(),
			exec,
			sess,
			chain,
			DefaultRetryPolicy(),
			func() *guards.GuardContext {
				return &guards.GuardContext{UserPrompt: "review this PR"}
			},
			retrypolicy.DecideGuardRetryAfterProgress,
			nil,
		)
		if !errors.Is(err, core.ErrPolicy) {
			t.Fatalf("err = %v, want core.ErrPolicy", err)
		}
		if exec.calls != 1 {
			t.Fatalf("model calls = %d, want 1 (zero extra post-response round-trips)", exec.calls)
		}
	})
}
