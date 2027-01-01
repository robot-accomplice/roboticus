package llm

import (
	"context"
	"errors"
	"testing"
	"time"

	"roboticus/internal/core"
)

func TestTurnPriority_LocalCooldownDefersBackgroundAfterInteractiveTurn(t *testing.T) {
	now := time.Date(2026, 12, 29, 20, 0, 0, 0, time.UTC)
	tp := &turnPriority{
		idleCooldown: 120 * time.Second,
		now:          func() time.Time { return now },
	}

	// Interactive turn runs and completes at T=0.
	turnCtx := core.WithLLMCaller(context.Background(), core.LLMCallerPipeline)
	_, releaseTurn, err := tp.enter(turnCtx, true)
	if err != nil {
		t.Fatalf("interactive enter: %v", err)
	}
	releaseTurn()

	// Background caller 30s later on a local route must be deferred.
	now = now.Add(30 * time.Second)
	bgCtx := core.WithLLMCaller(context.Background(), "session_nickname")
	if _, _, err := tp.enter(bgCtx, true); !errors.Is(err, ErrYieldedToTurn) {
		t.Fatalf("expected ErrYieldedToTurn during cooldown, got %v", err)
	}

	// Remote route is never gated by local cooldown.
	if _, releaseRemote, err := tp.enter(bgCtx, false); err != nil {
		t.Fatalf("remote route must not be deferred, got %v", err)
	} else {
		releaseRemote()
	}

	// Once cooldown elapses (T=121s), background caller is allowed on local route.
	now = now.Add(91 * time.Second)
	if _, releaseBG, err := tp.enter(bgCtx, true); err != nil {
		t.Fatalf("expected background allowed after cooldown, got %v", err)
	} else {
		releaseBG()
	}
}
