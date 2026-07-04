// Code organization: Telegram @-mention matching, split from telegram.go (~500-line cap).
package channel

import "strings"

// isTelegramUsernameChar reports whether b is a Telegram-username character
// ([A-Za-z0-9_]); used to bound an @handle match so "@bot" does not match "@bot_two".
func isTelegramUsernameChar(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z')
}

// containsBotMention reports whether text @-mentions the bot by its username, e.g.
// "@roboticus_bot", case-insensitively and as a WHOLE handle token. Unlike a display-
// name substring — which false-positives on merely TALKING ABOUT the bot ("is Neufreund
// online?") — an @handle is an explicit address, and the boundary checks stop it from
// matching another bot's handle (multi-bot disambiguation) or an email-like "x@handle".
func containsBotMention(text, botUsername string) bool {
	botUsername = strings.ToLower(strings.TrimPrefix(botUsername, "@"))
	if botUsername == "" {
		return false
	}
	handle := "@" + botUsername
	lower := strings.ToLower(text)
	for offset := 0; ; {
		i := strings.Index(lower[offset:], handle)
		if i < 0 {
			return false
		}
		i += offset
		end := i + len(handle)
		leadingOK := i == 0 || !isTelegramUsernameChar(lower[i-1])
		trailingOK := end >= len(lower) || !isTelegramUsernameChar(lower[end])
		if leadingOK && trailingOK {
			return true
		}
		offset = end
	}
}
