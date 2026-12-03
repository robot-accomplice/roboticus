package pipeline

import (
	"context"

	"kopos/internal/pipeline/slowpath"
)

// slowPathInform fires the user-facing slow-path notice once per CONVERSATION. Called from
// the watchdog when a stage crosses the liveness threshold. Two guards compose: the per-turn
// flag in pipelineContext stops repeated watchdog probes within one turn from spamming, and
// the session-scoped set (slowpath.Informer.MarkInformed) stops consecutive slow turns from
// repeating the notice across the conversation. A nil notifier is a no-op and does not
// consume the per-turn guard.
func (p *Pipeline) slowPathInform(ctx context.Context, pc *pipelineContext) {
	if !p.slowPath.Enabled() || pc == nil {
		return
	}
	if pc.slowPathInformed {
		return
	}
	pc.slowPathInformed = true

	sessionID := ""
	if pc.session != nil {
		sessionID = pc.session.ID
	}
	p.slowPath.Notify(ctx, sessionID, slowpath.Inform{
		Platform: pc.input.Platform,
		ChatID:   pc.input.ChatID,
		SenderID: pc.input.SenderID,
		AgentID:  pc.input.AgentID,
	})
}
