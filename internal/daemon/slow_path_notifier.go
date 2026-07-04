package daemon

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/pipeline"
)

// slowPathDeliverTimeout bounds the detached send of a proactive in-flight
// notice. Best-effort: the notice should still reach the user after the turn's
// context is cancelled, but must never run unbounded.
const slowPathDeliverTimeout = 10 * time.Second

// slowPathRouterNotifier delivers the pipeline's proactive "still working"
// notices to the user's channel. Deliver is NON-BLOCKING (the pipeline's
// watchdog goroutine fires it): the channel send runs in a short-lived, bounded,
// detached goroutine so slow network I/O never holds up liveness monitoring. The
// inform fires at most once per turn, so the goroutine count is bounded.
type slowPathRouterNotifier struct {
	router *channel.Router
}

func (n slowPathRouterNotifier) Deliver(ctx context.Context, inform pipeline.SlowPathInform) {
	if n.router == nil || inform.Platform == "" || inform.ChatID == "" || inform.Message == "" {
		return
	}
	go func() {
		// Detach from the turn ctx (the inform should still land if the turn is
		// cancelled) but stay bounded.
		sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), slowPathDeliverTimeout)
		defer cancel()
		if err := n.router.SendReply(sendCtx, inform.Platform, inform.ChatID, inform.Message); err != nil {
			log.Warn().Err(err).Str("platform", inform.Platform).
				Msg("slow-path inform delivery failed")
		}
	}()
}
