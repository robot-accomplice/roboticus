package guards

import "strings"

// ToolReplayLeakGuard blocks responses that echo the internal OpenAI-compat
// tool-replay transcript format ("Assistant requested tool ..." / "Tool result
// from ...") directly to the user.
//
// Recorded defect: live Telegram turn e1b67ad3d5ce80c9ee9e42d0580c1148 hit
// loop-detected finalization and qwen3-30b-a3b emitted a raw tool-replay block
// as its final user reply with guard_violations: null.
//
// Requests one clean retry (Verdict: GuardRetryRequested, Retry: true) so the
// model rewrites its answer in plain language without echoing internal replay markers.
type ToolReplayLeakGuard struct{}

var toolReplayLeakMarkers = []string{
	"assistant requested tool ",
	"tool result from ",
}

func (g *ToolReplayLeakGuard) Name() string { return "tool_replay_leak" }

func (g *ToolReplayLeakGuard) Check(content string) GuardResult {
	lower := strings.ToLower(content)
	for _, marker := range toolReplayLeakMarkers {
		if strings.Contains(lower, marker) {
			return GuardResult{
				Passed:  false,
				Blocked: false,
				Retry:   true,
				Reason:  "Do not imitate tool-call transcripts ('Assistant requested tool ...' / 'Tool result from ...') in prose; write only your plain-language reply to the user.",
				Verdict: GuardRetryRequested,
				ContractEvent: newGuardContractEvent(
					"tool_replay_leak",
					"disclosure",
					"reflect",
					"hard",
					"user-facing response must not contain internal tool-replay transcript markers",
					"response echoed internal tool-replay transcript format",
					"retry",
					"-1",
				),
			}
		}
	}
	return GuardResult{Passed: true, Content: content}
}
