package daemon

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/slowpath"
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

// slowPathNotifierIfEnabled returns the notifier only when the operator has turned the proactive
// notice on. The toggle is applied HERE, at the single wiring site, rather than as a branch inside
// the pipeline: with no notifier the pipeline's existing nil check already skips the whole path,
// so an off switch costs nothing per turn and there is one place to read to know whether the
// notice can fire at all. See core.AgentConfig.SlowPathInformEnabled for why the default is off.
//
// The nil is returned as an untyped nil, not a nil slowPathRouterNotifier: a typed nil in an
// interface is not nil, and would turn "disabled" into a notifier that silently does nothing.
func slowPathNotifierIfEnabled(cfg *core.Config, router *channel.Router) slowpath.Notifier {
	if cfg == nil || !cfg.Agent.SlowPathInformEnabled {
		return nil
	}
	return slowPathRouterNotifier{router: router}
}

func (n slowPathRouterNotifier) Deliver(ctx context.Context, inform slowpath.Inform) {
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
