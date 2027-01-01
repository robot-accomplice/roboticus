package daemon

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/channel"
	"roboticus/internal/core"
)

// routerChannelSender implements agenttools.ChannelSender over the live router. It is the
// adapter that keeps internal/agent/tools free of any channel import: the tool speaks in
// primitives and this type speaks channel (the shape internal/db/approvals_creator.go uses).
//
// It holds an ACCESSOR, not a *channel.Router. Boot phase 5 (phaseTools) registers the tools,
// phase 7 (phaseSkills) resolves the frozen persona tool surface, and phase 8 (phaseChannels)
// is the first point a router exists. Registering later would compile and boot, and
// personaGroups would then silently drop channel_send, because a name no registry provides is
// ignored at resolve time. So the tool registers early and resolves the router per call.
type routerChannelSender struct {
	router func() *channel.Router
}

// SendOnChannel formats the text for the platform and sends it through the router. The router
// is the one outbound path: it formats, it records channel health and it queues a transient
// failure for retry.
//
// A queued retry returns nil, exactly as a reply does, so the tool reports the message as sent.
// That is correct: the delivery queue owns it from that point and will deliver it. Only a
// PERMANENT failure comes back as an error.
func (s *routerChannelSender) SendOnChannel(ctx context.Context, platform, recipientID, content, key string) error {
	r := s.live()
	if r == nil {
		return fmt.Errorf("channel router not available")
	}
	msg := channel.FormattedOutbound(platform, recipientID, content)
	msg.IdempotencyKey = key
	err := r.SendTo(ctx, platform, msg)
	if err != nil {
		// The ONE place the raw platform error is recorded. It holds the API's HTTP response body
		// verbatim, so it is remote content and the tool must not render it to the model. The key
		// ties this line to the tool call and to the delivery queue row (Rule 13).
		log.Error().Err(err).Str("platform", platform).Str("idempotency_key", key).
			Msg("channel_send: the platform refused the message")
	}
	return err
}

// RegisteredChannels names the live adapters, sorted so the refusal text the model reads is
// stable. A nil router means none are up yet, which the tool reports as "no chat channel is
// registered" rather than guessing from config.
func (s *routerChannelSender) RegisteredChannels() []string {
	r := s.live()
	if r == nil {
		return nil
	}
	names := r.ChannelNames()
	sort.Strings(names)
	return names
}

func (s *routerChannelSender) live() *channel.Router {
	if s == nil || s.router == nil {
		return nil
	}
	return s.router()
}

// sendableChannelEnabled reports whether the operator has enabled at least one channel that
// channel_send may use. It reads channelRegistrars, the one table of channel names and their
// enable flags, so this question cannot drift from the channels the daemon actually registers.
func sendableChannelEnabled(cfg *core.Config) bool {
	if cfg == nil {
		return false
	}
	for _, reg := range channelRegistrars {
		if agenttools.ChannelSendExcludes(reg.name) {
			continue
		}
		if reg.enabled(cfg) {
			return true
		}
	}
	return false
}

// appendChannelSendGatedTools puts channel_send on the approval gate. A message the agent
// STARTS speaks for the principal to another person, so a person clears each one.
func appendChannelSendGatedTools(cfg *core.Config, gated []string) []string {
	if !sendableChannelEnabled(cfg) {
		return gated
	}
	for _, name := range agenttools.ChannelSendTools {
		if !slices.Contains(gated, name) {
			gated = append(gated, name)
		}
	}
	warnUngatedChannelSend(cfg)
	return gated
}

// warnUngatedChannelSend says out loud at boot that a sendable channel is configured but no
// person can approve a message on it, so every channel_send call is refused. The same silent
// failure the Slack advisory exists to prevent.
func warnUngatedChannelSend(cfg *core.Config) {
	if cfg.Approvals.Enabled {
		return
	}
	const msg = "a chat channel is enabled and channel_send is in the gated set, but approvals.enabled=false so no person can approve a message: every channel_send call is refused. Set approvals.enabled=true to let the agent start a message after approval."
	bootAdvisory(msg, func() {
		log.Warn().Strs("tools", agenttools.ChannelSendTools).Bool("approvals_enabled", false).Msg(msg)
	})
}
