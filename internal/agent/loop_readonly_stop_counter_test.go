package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestStopReadOnlyExploration_ReportsTriggerCounterForEachGuard(t *testing.T) {
	cases := []struct {
		name         string
		guard        string
		counter      int
		limit        int
		streak       int
		toolName     string
		wantContains []string
		wantAbsent   []string
	}{
		{
			name:         "unchanged_result uses trigger counter even when streak is 0",
			guard:        "unchanged_result",
			counter:      3,
			limit:        2,
			streak:       0,
			toolName:     "glob_files",
			wantContains: []string{"Not run.", "glob_files", "same result 3 times"},
			wantAbsent:   []string{"0 read-only calls"},
		},
		{
			name:         "unchanged_result_hard_cap uses trigger counter",
			guard:        "unchanged_result_hard_cap",
			counter:      4,
			limit:        4,
			streak:       0,
			toolName:     "list_directory",
			wantContains: []string{"Not run.", "list_directory", "same result 4 times"},
			wantAbsent:   []string{"0 read-only calls"},
		},
		{
			name:         "read_only_hard_cap uses trigger counter even when streak is 0",
			guard:        "read_only_hard_cap",
			counter:      12,
			limit:        12,
			streak:       0,
			toolName:     "read_file",
			wantContains: []string{"Not run.", "12 read-only calls"},
			wantAbsent:   []string{"0 read-only calls"},
		},
		{
			name:         "exploration_streak uses trigger counter",
			guard:        "exploration_streak",
			counter:      5,
			limit:        4,
			streak:       5,
			toolName:     "list_directory",
			wantContains: []string{"Not run.", "5 read-only calls in a row"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := &Loop{
				config:                    LoopConfig{MaxReadOnlyExploration: 4},
				readOnlyExplorationStreak: tc.streak,
			}
			sess := NewSession("sess-readonly-stop", "user", "system")
			call := llm.ToolCall{
				ID:   "call-1",
				Type: "function",
				Function: llm.ToolCallFunc{
					Name:      tc.toolName,
					Arguments: `{}`,
				},
			}
			trig := readOnlyGuardTrigger{
				fired:   true,
				guard:   tc.guard,
				counter: tc.counter,
				limit:   tc.limit,
			}
			l.stopReadOnlyExploration(context.Background(), sess, []llm.ToolCall{call}, trig)

			msgs := sess.Messages()
			if len(msgs) == 0 {
				t.Fatal("expected suppressed tool result message in session")
			}
			got := msgs[len(msgs)-1].Content
			for _, want := range tc.wantContains {
				if !strings.Contains(got, want) {
					t.Errorf("stop message = %q, want substring %q", got, want)
				}
			}
			for _, absent := range tc.wantAbsent {
				if strings.Contains(got, absent) {
					t.Errorf("stop message = %q, must not contain %q", got, absent)
				}
			}
		})
	}
}
