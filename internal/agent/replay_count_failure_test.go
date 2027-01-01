package agent

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

// A replay counts only earlier SUCCESSFUL runs. The count read the "Error: " text prefix, so it
// misjudged two real cases: a failed result whose content compaction had rewritten (the prefix is
// gone, so the failure counted as a success and could suppress a legitimate retry), and a
// successful result whose own output starts with "Error:" (a log line or grep hit, so it did not
// count). The executor's typed verdict decides.
func TestSuccessfulReplayCountUsesTheTypedFailureVerdict(t *testing.T) {
	fp := agenttools.ReplayFingerprintForResult("write_file", "", nil)

	failed := NewSession("s1", "a", "A")
	failed.AddToolResult("c1", "write_file", "disk full", true)
	msgs := failed.Messages()
	msgs[len(msgs)-1].Content = "[compacted tool output]" // what a content rewrite leaves
	failed.SetMessages(msgs)
	if n := successfulReplayCount(failed, "write_file", fp); n != 0 {
		t.Errorf("failed result counted as a successful replay: %d", n)
	}

	succeeded := NewSession("s2", "a", "A")
	succeeded.AddToolResult("c2", "write_file", "Error: lines found in app.log were written to report.txt", false)
	if n := successfulReplayCount(succeeded, "write_file", fp); n != 1 {
		t.Errorf("successful result starting with \"Error:\" not counted: %d", n)
	}
}
