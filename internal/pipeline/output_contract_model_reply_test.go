// Code organization: part of package pipeline's tests, split by responsibility (~500-line cap).
package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

// contractExecutor answers with prose that breaks the turn's output contract, after an optional
// tool result the framework could have copied in its place.
type contractExecutor struct {
	toolOutput string
	reply      string
}

func (e *contractExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	if e.toolOutput != "" {
		session.AddToolResult("c1", "bash", e.toolOutput, false)
	}
	session.AddAssistantMessage(e.reply, nil)
	return e.reply, 1, nil
}

// An output contract ("answer with only READY", "reply with just the number") is the model's to
// meet. The note restates it (outputContractNote) and OutputContractGuard asks the model to retry.
// The framework used to overwrite a reply that missed it with the literal, or with a number copied
// from the tool output (projectCountOnlyResultFromToolEvidence, ProjectReplyOnlyLiteralResult,
// removed 2026-12-08). That is framework text in the model's place. A reply that misses the contract
// now goes out as the model wrote it, or the turn fails; the framework's value never ships.
func TestPipeline_OutputContractNeverShipsFrameworkText(t *testing.T) {
	cases := map[string]struct {
		prompt, toolOutput, reply, frameworkValue string
	}{
		"reply-only literal": {
			prompt:         "Answer with only READY if you still know the topic.",
			reply:          "Ready, I still know the topic.",
			frameworkValue: "READY",
		},
		"count only": {
			prompt:         "How many files are in tmp? Reply with just the number.",
			toolOutput:     "7",
			reply:          "There are seven files in tmp.",
			frameworkValue: "7",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			exec := &contractExecutor{toolOutput: tc.toolOutput, reply: tc.reply}
			pipe := New(PipelineDeps{Store: testutil.TempStore(t), Executor: exec})

			outcome, err := pipe.Run(context.Background(), PresetAPI(), Input{Content: tc.prompt, AgentID: "test"})
			if err != nil {
				return // the turn failed: allowed, and no framework text shipped
			}
			got := strings.TrimSpace(outcome.Content)
			if got == tc.frameworkValue {
				t.Fatalf("the framework replaced the model's reply with %q", got)
			}
			if got != tc.reply {
				t.Fatalf("reply = %q, want the model's own text %q", got, tc.reply)
			}
		})
	}
}
