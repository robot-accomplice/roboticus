package core

import "fmt"

// Slack modes. The mode decides which Slack identity the EA acts as and which token it needs.
const (
	// SlackModeUser acts as the EA's own Slack user account (a user token, xoxp-). It is the
	// EA's account, not the operator's: give the EA its own Slack user and install the app as
	// that user. The EA then reads and posts as a person does, search included.
	SlackModeUser = "user"
	// SlackModeBot acts as the Slack app's bot user (a bot token, xoxb-). A bot reads only the
	// conversations it is a member of and cannot search.
	SlackModeBot = "bot"
)

// SlackConfig holds Slack adapter settings. The adapter connects out to Slack over Socket
// Mode (a WebSocket the daemon opens), so no inbound HTTP endpoint is needed. The tokens come
// only from the keystore: slack_user_token (xoxp-, user mode) or slack_bot_token (xoxb-, bot
// mode), plus slack_app_token (xapp-, both modes) for Socket Mode. They are never read from
// the environment or stored in config.
type SlackConfig struct {
	// Enabled turns the Slack adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// Mode is "user" (the EA's own Slack user account, not the operator's) or "bot" (the
	// app's bot user). It has no default: an enabled Slack channel without a mode fails
	// validation, and the daemon never falls back from one mode's token to the other's. The mode
	// also sets the tools: slack_search_messages is registered in user mode only, because Slack
	// refuses search with a bot token. Both modes register the write tools; slack_post_message
	// and slack_add_reaction run only after a person approves each call.
	Mode string `json:"mode,omitempty" toml:"mode" mapstructure:"mode"`
	// AllowedChannelIDs restricts which Slack conversation ids (C…, G…, D…) may reach the agent.
	// A message passes when its conversation is listed here OR its sender is in allowed_user_ids.
	// Both lists empty allows none.
	AllowedChannelIDs []string `json:"allowed_channel_ids,omitempty" toml:"allowed_channel_ids" mapstructure:"allowed_channel_ids"`
	// AllowedUserIDs restricts which Slack user ids (U…, W…) may reach the agent from any
	// conversation the EA is in, including direct messages.
	AllowedUserIDs []string `json:"allowed_user_ids,omitempty" toml:"allowed_user_ids" mapstructure:"allowed_user_ids"`
}

// validateSlack fails an enabled Slack channel whose mode is missing or unknown. A missing mode
// is an error, not a default, because the two modes act as different Slack identities.
func (c *Config) validateSlack() error {
	s := c.Channels.Slack
	if s == nil || !s.Enabled {
		return nil
	}
	if s.Mode != SlackModeUser && s.Mode != SlackModeBot {
		return fmt.Errorf("%w: channels.slack.mode must be %q or %q when slack is enabled; got %q",
			ErrConfig, SlackModeUser, SlackModeBot, s.Mode)
	}
	return nil
}
