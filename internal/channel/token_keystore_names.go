package channel

import "roboticus/internal/core"

// Default keystore entry names a channel's runtime token is resolved from. The daemon
// resolves channel tokens via resolveChannelToken("", <name>, keystore) using these
// fixed names (token_ref is not consulted for these channels), so the channel-health
// view (channelstate) MUST check the SAME names — otherwise it reports
// "missing_token_ref" for a channel that is actually configured and working (#17).
const (
	DefaultTelegramTokenKeystoreName = "telegram_bot_token"
	DefaultWhatsAppTokenKeystoreName = "whatsapp_api_token"
	DefaultDiscordTokenKeystoreName  = "discord_bot_token"
	DefaultMatrixTokenKeystoreName   = "matrix_access_token"
	// Slack needs two tokens: the Web API token (the EA's own user token in user mode, the bot
	// token in bot mode) and the app-level token, which opens Socket Mode in both modes.
	DefaultSlackBotTokenKeystoreName  = "slack_bot_token"
	DefaultSlackUserTokenKeystoreName = "slack_user_token"
	DefaultSlackAppTokenKeystoreName  = "slack_app_token"
)

// SlackTokenKeystoreName returns the keystore entry of the Slack Web API token for a
// channels.slack.mode value: slack_user_token in user mode, slack_bot_token in bot mode. It
// returns "" for any other mode. There is no fallback between modes: config validation
// rejects an unknown mode, and a caller that gets "" must fail.
func SlackTokenKeystoreName(mode string) string {
	switch mode {
	case core.SlackModeUser:
		return DefaultSlackUserTokenKeystoreName
	case core.SlackModeBot:
		return DefaultSlackBotTokenKeystoreName
	}
	return ""
}
