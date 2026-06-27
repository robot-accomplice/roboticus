package channel

import (
	"sync"

	"github.com/rs/zerolog/log"
)

// Channel allowlists default to deny-on-empty and drop non-allowlisted senders.
// That deny is a correct safe default, but it was logged at DEBUG only — a silent
// drop (triage #8): the operator could not tell that a message had arrived and been
// refused, nor which sender to onboard. notifyDeniedSender makes the FIRST deny from
// each sender visible at WARN with onboarding guidance, while repeats stay at DEBUG so
// a chatty or spamming denied sender cannot flood the log. The seen-set is capped and
// reset when full so a flood of distinct sender IDs cannot grow it unbounded.

const deniedSenderSeenCap = 512

var (
	deniedSenderMu   sync.Mutex
	deniedSenderSeen = make(map[string]struct{})
)

// markDeniedSenderSeen records a (channel, sender) deny and reports whether this is
// the FIRST time it has been seen (so the caller WARNs once, then DEBUGs repeats).
// The seen-set is reset when it reaches deniedSenderSeenCap so a flood of distinct
// sender IDs cannot grow it unbounded. Safe for concurrent use.
func markDeniedSenderSeen(key string) (firstTime bool) {
	deniedSenderMu.Lock()
	defer deniedSenderMu.Unlock()
	if _, seen := deniedSenderSeen[key]; seen {
		return false
	}
	if len(deniedSenderSeen) >= deniedSenderSeenCap {
		deniedSenderSeen = make(map[string]struct{})
	}
	deniedSenderSeen[key] = struct{}{}
	return true
}

// notifyDeniedSender records that a non-allowlisted sender was dropped on a channel
// and surfaces it: WARN (with the sender and how to permit it) the first time that
// sender is seen, DEBUG on repeats. Safe for concurrent use; never blocks the channel.
func notifyDeniedSender(channel, sender string) {
	if !markDeniedSenderSeen(channel + ":" + sender) {
		log.Debug().Str("channel", channel).Str("sender", sender).
			Msg("channel: dropped a message from a sender not in the allowlist (repeat)")
		return
	}
	log.Warn().Str("channel", channel).Str("sender", sender).
		Msg("channel: dropped a message from a sender NOT in the allowlist — add this sender to the channel's allowlist to permit it")
}
