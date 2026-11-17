package core

// SlackConfig holds Slack bot adapter settings. The adapter connects out to Slack over Socket
// Mode (a WebSocket the daemon opens), so no inbound HTTP endpoint is needed. The bot token
// (xoxb-) and the app-level token (xapp-) come only from the keystore entries slack_bot_token
// and slack_app_token: they are never read from the environment or stored in config.
type SlackConfig struct {
	// Enabled turns the Slack adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// AllowedChannelIDs restricts which Slack conversation ids (C…, G…, D…) may reach the agent.
	// A message passes when its conversation is listed here OR its sender is in allowed_user_ids.
	// Both lists empty allows none.
	AllowedChannelIDs []string `json:"allowed_channel_ids,omitempty" toml:"allowed_channel_ids" mapstructure:"allowed_channel_ids"`
	// AllowedUserIDs restricts which Slack user ids (U…, W…) may reach the agent from any
	// conversation the bot is in, including direct messages.
	AllowedUserIDs []string `json:"allowed_user_ids,omitempty" toml:"allowed_user_ids" mapstructure:"allowed_user_ids"`
}
