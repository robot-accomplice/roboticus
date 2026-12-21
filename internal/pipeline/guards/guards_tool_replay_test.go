package guards

import "testing"

func TestToolReplayLeakGuard_BlocksRawToolReplayEcho(t *testing.T) {
	g := &ToolReplayLeakGuard{}

	leaked := `Assistant requested tool get_config with arguments {"section": "telegram"}.
Tool result from get_config: {"telegram": {"bot_username": "DuncanEA_bot"}}`

	res := g.Check(leaked)
	if res.Passed || res.Blocked || !res.Retry || res.Verdict != GuardRetryRequested {
		t.Fatalf("expected GuardRetryRequested (Retry=true) so the turn recovers cleanly, got: %+v", res)
	}

	clean := `I switched the daily book review reminder to deliver here on Telegram.`
	resClean := g.Check(clean)
	if !resClean.Passed || resClean.Blocked {
		t.Fatalf("ordinary reply should pass ToolReplayLeakGuard, got: %+v", resClean)
	}
}
