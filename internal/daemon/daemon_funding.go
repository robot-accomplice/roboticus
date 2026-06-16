package daemon

import (
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/api"
)

// wireFundingNotifications connects the LLM service's credit-exhaustion
// transitions to the operator-notification path. This is the user-facing half of
// funding-aware routing: deprioritizing an unfunded provider is invisible on its
// own, so the user is told when a provider is paused (with how to restore it) and
// told when it is back. The observer fires only on genuine transitions, so it
// does not notify for startup-restored state or repeated skipped attempts.
func (d *Daemon) wireFundingNotifications() {
	if d == nil || d.llm == nil {
		return
	}
	d.llm.SetFundingObserver(d.publishFundingNotification)
}

// publishFundingNotification emits one operator notification per funding
// transition and refreshes the breakers dashboard topic, mirroring the agency
// outcome path. Funding alerts are operational health (a provider going dark
// affects every turn), so they are not gated by the agency notification policy.
func (d *Daemon) publishFundingNotification(provider string, paused bool) {
	if d == nil || d.eventBus == nil {
		return
	}
	state := "restored"
	if paused {
		state = "paused"
	}
	log.Warn().Str("provider", provider).Bool("paused", paused).
		Msg("provider funding transition — surfacing to operator")
	d.eventBus.PublishEvent("breakers.funding", map[string]any{
		"provider":      provider,
		"state":         state,
		"origin":        "runtime",
		"operator_text": fundingOperatorText(provider, paused),
	})
	d.eventBus.NotifyTopicChanged(api.TopicBreakers)
}

// fundingOperatorText is the user-facing copy for a funding transition. The
// paused message names both recovery paths (auto-retry and the immediate reset
// command) so the user has a clear journey back; the restored message confirms
// the provider is in rotation again.
func fundingOperatorText(provider string, paused bool) string {
	if paused {
		return fmt.Sprintf(
			"⚠️ %s is out of credits and has been paused. Your requests are still being handled by other models. "+
				"Top up your %s account and roboticus will automatically retry it within about an hour, "+
				"or run `roboticus circuit reset %s` to restore it immediately.",
			provider, provider, provider)
	}
	return fmt.Sprintf("✅ %s funding restored — it is back in rotation.", provider)
}
