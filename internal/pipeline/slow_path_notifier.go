package pipeline

import (
	"context"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/slowpath"
	"roboticus/internal/pipeline/turndiag"
)

// slowPathInform fires the user-facing slow-path notice once per CONVERSATION. Called from
// the watchdog when a stage crosses the liveness threshold. Two guards compose: the per-turn
// flag in pipelineContext stops repeated watchdog probes within one turn from spamming, and
// the session-scoped set (slowpath.Informer.MarkInformed) stops consecutive slow turns from
// repeating the notice across the conversation. A nil notifier is a no-op and does not
// consume the per-turn guard.
func (p *Pipeline) slowPathInform(ctx context.Context, pc *pipelineContext, live turndiag.LivenessSnapshot) {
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
		Signal:   classifyLivenessSignal(ctx, live),
	})
}

func classifyLivenessSignal(ctx context.Context, live turndiag.LivenessSnapshot) *slowpath.LivenessSignal {
	if tracker := llm.QueueWaitFromContext(ctx); tracker != nil {
		if queued, ahead, provider := tracker.Snapshot(); queued {
			return &slowpath.LivenessSignal{
				State:      slowpath.LivenessQueued,
				Activity:   "waiting for local model slot",
				QueueAhead: ahead,
				Provider:   provider,
			}
		}
	}
	switch live.Phase {
	case "initial_model_call_wait", "multi_step_model_call_wait":
		return &slowpath.LivenessSignal{
			State:    slowpath.LivenessLive,
			Activity: "generating response",
		}
	case "retry_model_call_wait":
		return &slowpath.LivenessSignal{
			State:    slowpath.LivenessLive,
			Activity: "retrying model response",
		}
	case "verification_or_guard_recovery":
		return &slowpath.LivenessSignal{
			State:    slowpath.LivenessLive,
			Activity: "verifying response",
		}
	case "pre_attempt_orchestration", "orchestration_wait":
		return &slowpath.LivenessSignal{
			State:    slowpath.LivenessStalled,
			Activity: live.Message,
		}
	default:
		return nil
	}
}
