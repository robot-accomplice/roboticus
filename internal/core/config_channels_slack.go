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

// CalendarConfig holds calendar adapter settings. The first backend is CalDAV with
// iCalendar, chosen on KOP-294 because one open protocol reaches several providers and
// keeps the delegate-only access model: the assistant uses its own account against a
// delegated calendar URL.
type CalendarConfig struct {
	// Enabled turns the calendar adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// CalDAVURL is the calendar collection URL the client reads and writes. It is one
	// endpoint for both directions, unlike the separate IMAP and SMTP hosts of email.
	CalDAVURL string `json:"caldav_url" toml:"caldav_url" mapstructure:"caldav_url"`
	// Username is the delegate account name used for CalDAV auth. The password is never
	// stored here: it comes from the keystore.
	Username string `json:"username" toml:"username" mapstructure:"username"`
	// CredentialRef names the keystore entry holding the account password. Passwords are
	// never read from the environment or stored in config.
	CredentialRef string `json:"credential_ref,omitempty" toml:"credential_ref" mapstructure:"credential_ref"`
	// OAuth2TokenEnv names the environment variable holding an OAuth2 access token (with use_oauth2).
	OAuth2TokenEnv string `json:"oauth2_token_env,omitempty" toml:"oauth2_token_env" mapstructure:"oauth2_token_env"`
	// UseOAuth2 authenticates with an OAuth2 token instead of a password.
	UseOAuth2 bool `json:"use_oauth2" toml:"use_oauth2" mapstructure:"use_oauth2"`
	// OAuth2TokenURL is the provider token endpoint used to refresh the access token (with
	// use_oauth2). The refresh token comes from the keystore (calendar_oauth2_refresh_token).
	// Empty disables refresh: the token from oauth2_token_env is used until it expires.
	OAuth2TokenURL string `json:"oauth2_token_url,omitempty" toml:"oauth2_token_url" mapstructure:"oauth2_token_url"`
	// OAuth2ClientID is the OAuth client id the refresh is made for (with oauth2_token_url).
	// A client secret, when the provider needs one, comes from the keystore
	// (calendar_oauth2_client_secret).
	OAuth2ClientID string `json:"oauth2_client_id,omitempty" toml:"oauth2_client_id" mapstructure:"oauth2_client_id"`
	// TimeZone is the IANA time zone the principal's hours are read in (e.g. Asia/Dubai).
	// Empty leaves the runtime to fall back to the host zone.
	TimeZone string `json:"time_zone,omitempty" toml:"time_zone" mapstructure:"time_zone"`
	// WorkingHours is the free-time search window, for example "Mon-Fri 09:00-17:00". Empty means
	// no working hours, so the search finds no free time.
	WorkingHours string `json:"working_hours,omitempty" toml:"working_hours" mapstructure:"working_hours"`
	// ProposedSlotCount is the most free slots one search returns (EA-R14). 0 means the search
	// returns no slots: the cap is a required setting with no shipped value.
	ProposedSlotCount int `json:"proposed_slot_count,omitempty" toml:"proposed_slot_count" mapstructure:"proposed_slot_count"`
	// PollIntervalSecs is how often the calendar is polled. 0 = auto.
	PollIntervalSecs int `json:"poll_interval_seconds" toml:"poll_interval_seconds" mapstructure:"poll_interval_seconds"`
}
