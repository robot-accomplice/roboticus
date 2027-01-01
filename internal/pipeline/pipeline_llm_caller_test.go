package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

func TestPipelineLLMCaller_BackgroundChannelsYieldToUserTurns(t *testing.T) {
	bg := context.Background()
	for _, ch := range []string{"cron", "agency", "heartbeat", "background", "CRON", " Agency "} {
		got := pipelineLLMCaller(bg, ch)
		if got == core.LLMCallerPipeline {
			t.Errorf("channel %q must not tag as foreground %q (would bypass local-model turnPriority)", ch, core.LLMCallerPipeline)
		}
	}
	for _, ch := range []string{"telegram", "slack", "discord", "api", "tui", ""} {
		if got := pipelineLLMCaller(bg, ch); got != core.LLMCallerPipeline {
			t.Errorf("foreground channel %q: got caller %q, want %q", ch, got, core.LLMCallerPipeline)
		}
	}
	// An explicit caller tag on ctx is preserved.
	explicit := core.WithLLMCaller(bg, "custom_background_worker")
	if got := pipelineLLMCaller(explicit, "telegram"); got != "custom_background_worker" {
		t.Errorf("explicit caller tag overwritten: got %q, want custom_background_worker", got)
	}
}
