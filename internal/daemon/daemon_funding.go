package daemon

import (
	"fmt"
	"sync"

	"github.com/rs/zerolog/log"

	"roboticus/internal/api"
)

// fundingNotificationLatch enforces "notify once, then shut up" for provider
// funding alerts. Without it, a marginally-funded provider could be re-announced
// every time its breaker re-confirms exhaustion or briefly recovers and re-trips
// — hounding the user. The latch emits exactly ONE "paused" per outage episode
// and exactly ONE "restored" when that episode ends, suppressing everything in
// between. An operator reset clears the latch (the explicit "I've handled it"
// acknowledgement), so the next genuine outage is a fresh episode that notifies
// again.
type fundingNotificationLatch struct {
	mu       sync.Mutex
	notified map[string]bool // provider -> a paused notification is outstanding
}

func newFundingNotificationLatch() *fundingNotificationLatch {
	return &fundingNotificationLatch{notified: map[string]bool{}}
}

// shouldNotify records the transition and reports whether a notification should
// be sent. paused=true is an outage; paused=false is a recovery. A second paused
// for an already-notified provider is suppressed (the user was already told); a
// recovery is announced only if an outage was outstanding, so a spurious or
// flapping recovery never produces a lone "restored".
func (l *fundingNotificationLatch) shouldNotify(provider string, paused bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if paused {
		if l.notified[provider] {
			return false
		}
		l.notified[provider] = true
		return true
	}
	if !l.notified[provider] {
		return false
	}
	delete(l.notified, provider)
	return true
}

// wireFundingNotifications connects the LLM service's credit-exhaustion
// transitions to the operator-notification path. This is the user-facing half of
// funding-aware routing: deprioritizing an unfunded provider is invisible on its
// own, so the user is told when a provider is paused (with how to restore it) and
// told when it is back — but only once each, never on a loop.
func (d *Daemon) wireFundingNotifications() {
	if d == nil || d.llm == nil {
		return
	}
	if d.fundingNotifier == nil {
		d.fundingNotifier = newFundingNotificationLatch()
	}
	d.llm.SetFundingObserver(d.publishFundingNotification)
}

// publishFundingNotification emits at most one operator notification per funding
// transition (gated by the latch) and refreshes the breakers dashboard topic,
// mirroring the agency outcome path. Funding alerts are operational health (a
// provider going dark affects every turn), so they are not gated by the agency
// notification policy.
func (d *Daemon) publishFundingNotification(provider string, paused bool) {
	if d == nil || d.eventBus == nil {
		return
	}
	if d.fundingNotifier != nil && !d.fundingNotifier.shouldNotify(provider, paused) {
		return // already told the user about this episode; stay silent
	}
	state := "restored"
	if paused {
		state = "paused"
	}
	log.Warn().Str("provider", provider).Bool("paused", paused).
		Msg("provider funding transition — surfacing to operator (once per episode)")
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
// command) and promises it will not repeat, so the user knows they will not be
// hounded; the restored message confirms the provider is in rotation again.
func fundingOperatorText(provider string, paused bool) string {
	if paused {
		return fmt.Sprintf(
			"⚠️ %s is out of credits and has been paused. Your requests are still being handled by other models. "+
				"Top up your %s account and roboticus will automatically retry it within about an hour, "+
				"or run `roboticus circuit reset %s` to restore it immediately. "+
				"This is a one-time alert — you will only hear about %s again when it is back.",
			provider, provider, provider, provider)
	}
	return fmt.Sprintf("✅ %s funding restored — it is back in rotation.", provider)
}
