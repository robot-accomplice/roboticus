package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/testutil"
)

type inFlightProbeExecutor struct{ during int64 }

func (e *inFlightProbeExecutor) RunLoop(_ context.Context, session *Session) (string, int, error) {
	e.during = TurnsInFlight()
	session.AddAssistantMessage("done", nil)
	return "done", 1, nil
}

// Background memory consolidation must wait while a turn runs: on a single-slot local server it
// takes the slot, and the turn's next call re-reads its whole prompt. Recorded 2026-12-08 12:23-12:25:
// consolidation calls ran between the calls of cron turns, 6 full re-reads, because only chat-channel
// turns were counted. Every turn goes through Run, so Run counts it, whatever the entry point.
func TestRun_CountsTheTurnWhileItRuns(t *testing.T) {
	exec := &inFlightProbeExecutor{}
	pipe := New(PipelineDeps{Store: testutil.TempStore(t), Executor: exec})
	before := TurnsInFlight()

	if _, err := pipe.Run(context.Background(), PresetCron(), Input{Content: "check the inbox", AgentID: "test"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if exec.during != before+1 {
		t.Fatalf("TurnsInFlight during a cron turn = %d, want %d", exec.during, before+1)
	}
	if after := TurnsInFlight(); after != before {
		t.Fatalf("TurnsInFlight after the turn = %d, want %d", after, before)
	}
}
