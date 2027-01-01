package daemon

import (
	"strings"

	"github.com/rs/zerolog/log"
)

// announceStartup queues an "agent is online" message to the AUTHORITATIVE OPERATOR on
// each channel listed in channels.startup_announcements. It enqueues via the delivery
// queue (not a direct send) so the announcement is delivered once the adapter is ready —
// no race with channel startup — and skips any channel with no resolvable operator
// recipient. Restores the startup-announcement feature the dashboard control exposed.
func (d *Daemon) announceStartup() {
	if d.router == nil || d.cfg == nil {
		return
	}
	platforms := d.cfg.Channels.StartupAnnouncements
	if len(platforms) == 0 {
		return
	}
	queue := d.router.DeliveryQueue()
	if queue == nil {
		return
	}
	name := strings.TrimSpace(d.cfg.Agent.Name)
	if name == "" {
		name = "Roboticus"
	}
	msg := name + " is online."
	for _, p := range platforms {
		platform := strings.ToLower(strings.TrimSpace(p))
		if platform == "" {
			continue
		}
		recipient, err := testRecipientFor(d.cfg, platform)
		if err != nil {
			log.Warn().Err(err).Str("platform", platform).
				Msg("startup announcement skipped: no operator recipient for this channel")
			continue
		}
		queue.Enqueue(platform, recipient, msg)
		log.Info().Str("platform", platform).Str("recipient", recipient).
			Msg("startup announcement queued for the operator")
	}
}
