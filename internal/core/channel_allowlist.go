package core

import (
	netmail "net/mail"
	"strconv"
	"strings"
)

// ChannelAllowlist answers, for one inbound message, the two questions
// ResolveChannelClaim's layer-1 grant asks: is an allowlist configured for this
// channel, and is this sender in it?
//
// It exists as ONE implementation because the previous answer was a daemon method,
// isSenderAllowed, that returned `true` from both of its branches. It never read the
// senderID or chatID it was given, and it consulted
// security.filesystem.deny_on_empty_allowlist -- a FILESYSTEM setting -- to answer a
// CHANNEL question. Its callers additionally hardcoded AllowlistConfigured:true, so the
// grant condition `AllowlistConfigured && SenderInAllowlist` was unconditionally true and
// every inbound sender received allowlist authority (Peer by default), which clears
// RiskCaution at the tool sinks.
//
// That defect had already been "fixed" once: internal/api/routes/admin_webhooks.go
// records replacing a hardcoded `SenderInAllowlist: true` with a call to
// d.isSenderAllowed, naming it as "precisely this decision" -- moving a hardcoded true
// into a function that hardcoded true. One implementation, here, is the answer to that.
//
// An EMPTY allowlist reports configured=false, not allowed=true. An operator who has
// listed nobody has authorised nobody; the layer simply grants nothing and the sender
// falls to whatever other layer grants. Adapter admission is a separate, earlier filter:
// this governs AUTHORITY, not whether the message is delivered.
func (c *Config) ChannelAllowlist(platform, senderID, chatID string) (configured, allowed bool) {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "telegram":
		if c.Channels.Telegram == nil || len(c.Channels.Telegram.AllowedChatIDs) == 0 {
			return false, false
		}
		return true, matchesInt64(c.Channels.Telegram.AllowedChatIDs, chatID, senderID)
	case "discord":
		// Discord's allowlist is GUILD-granular; DiscordConfig has no per-user list, so
		// every member of an allowlisted guild matches. That is the configured surface,
		// and it is recorded here rather than silently treated as per-user.
		if c.Channels.Discord == nil || len(c.Channels.Discord.AllowedGuildIDs) == 0 {
			return false, false
		}
		return true, matchesString(c.Channels.Discord.AllowedGuildIDs, chatID, senderID)
	case "slack":
		// Slack has two lists. A channel id matches only the conversation (every member of an
		// allowlisted channel matches, as with Discord guilds); a user id matches only the sender.
		// The id spaces are kept apart so a user id never admits a conversation, and back.
		s := c.Channels.Slack
		if s == nil || (len(s.AllowedChannelIDs) == 0 && len(s.AllowedUserIDs) == 0) {
			return false, false
		}
		return true, matchesString(s.AllowedChannelIDs, chatID) || matchesString(s.AllowedUserIDs, senderID)
	case "signal":
		if c.Channels.Signal == nil || len(c.Channels.Signal.AllowedNumbers) == 0 {
			return false, false
		}
		return true, matchesString(c.Channels.Signal.AllowedNumbers, senderID, chatID)
	case "whatsapp":
		if c.Channels.WhatsApp == nil || len(c.Channels.WhatsApp.AllowedNumbers) == 0 {
			return false, false
		}
		return true, matchesString(c.Channels.WhatsApp.AllowedNumbers, senderID, chatID)
	case channelEmail:
		if c.Channels.Email == nil || len(c.Channels.Email.AllowedSenders) == 0 {
			return false, false
		}
		// The email adapter stamps SenderID from the RAW From: header, which in ordinary
		// mail is a display-name form ("Alice <alice@example.com>"). An operator writes
		// the bare address, so comparing the raw strings makes the allowlist inert on the
		// one channel where it is the only control. Compare parsed addresses.
		return true, matchesEmail(c.Channels.Email.AllowedSenders, senderID, chatID)
	default:
		// A channel with no allowlist surface cannot produce an allowlist grant. Saying
		// so is the point: the previous code answered "allowed" for platforms it had
		// never heard of.
		return false, false
	}
}

// matchesString reports whether any candidate is in the list, compared
// case-insensitively after trimming so a configured address and a wire value that differ
// only in case or whitespace are not treated as different senders.
func matchesString(list []string, candidates ...string) bool {
	for _, entry := range list {
		e := strings.ToLower(strings.TrimSpace(entry))
		if e == "" {
			continue
		}
		for _, candidate := range candidates {
			if e == strings.ToLower(strings.TrimSpace(candidate)) {
				return true
			}
		}
	}
	return false
}

// matchesInt64 compares numeric ids that arrive as strings on the wire.
func matchesInt64(list []int64, candidates ...string) bool {
	for _, candidate := range candidates {
		n, err := strconv.ParseInt(strings.TrimSpace(candidate), 10, 64)
		if err != nil {
			continue
		}
		for _, entry := range list {
			if entry == n {
				return true
			}
		}
	}
	return false
}

// matchesEmail compares addresses after parsing off any display name, so
// "Alice <alice@example.com>" and "alice@example.com" are the same sender. It mirrors
// internal/mail.normalizedEmailAddress; core cannot import internal/mail, and net/mail
// is stdlib, so the parse is shared by construction rather than by copied logic.
func matchesEmail(list []string, candidates ...string) bool {
	for _, entry := range list {
		e := normalizeEmailAddress(entry)
		if e == "" {
			continue
		}
		for _, candidate := range candidates {
			if e == normalizeEmailAddress(candidate) {
				return true
			}
		}
	}
	return false
}

// normalizeEmailAddress reduces an address to its comparable form: the bare address,
// lowercased. A value that does not parse falls back to the trimmed lowercase string so
// a malformed header can still be matched exactly rather than silently becoming empty.
func normalizeEmailAddress(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	if addr, err := netmail.ParseAddress(trimmed); err == nil {
		return strings.ToLower(strings.TrimSpace(addr.Address))
	}
	return strings.ToLower(trimmed)
}
