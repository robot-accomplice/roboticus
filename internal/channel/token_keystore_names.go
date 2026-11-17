package channel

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
	// Slack needs two tokens: the bot token sends messages, the app-level token opens Socket Mode.
	DefaultSlackBotTokenKeystoreName = "slack_bot_token"
	DefaultSlackAppTokenKeystoreName = "slack_app_token"
)
