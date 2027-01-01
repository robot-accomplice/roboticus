package core

import (
	"regexp"
	"time"
)

const (
	// DefaultListenMaxSegmentSeconds bounds how long one voiced run may grow before
	// the segmenter force-closes it, so a continuous or falsely-voiced source (music,
	// a TV, ambient talk that never drops below the VAD thresholds) cannot grow the
	// segment buffer without bound until the process runs out of memory.
	DefaultListenMaxSegmentSeconds = 30
	// DefaultListenHandleTimeoutSeconds bounds one segment's transcribe-plus-dispatch
	// so a hung transcriber or a stalled pipeline run cannot block the capture loop
	// forever. It is generous enough not to abandon a legitimately slow local turn.
	DefaultListenHandleTimeoutSeconds = 300
	// DefaultListenSTTBackend is the always-on listen loop's default speech-to-text
	// engine. It is LOCAL, not the cloud [voice] default: an always-on ambient
	// microphone transcribes on-device by default so captured audio never leaves the
	// machine without an explicit operator opt-in. "local" resolves to the
	// platform-appropriate local engine (whisper.cpp, or the macOS Speech helper on
	// darwin) in voice.NormalizeBackend.
	DefaultListenSTTBackend = "local"
)

// ListenConfig holds always-on local listening settings (zero-means-default).
type ListenConfig struct {
	// Enabled starts the listen session when the daemon boots.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// DeviceID selects the capture input device. Empty auto-selects the capture
	// provider's own default input, which is the turnkey behavior.
	DeviceID string `json:"device_id,omitempty" toml:"device_id" mapstructure:"device_id"`
	// WakePhrase is the literal phrase that triggers a turn. Empty uses the shipped
	// default (DefaultListenWakePhrase).
	WakePhrase string `json:"wake_phrase,omitempty" toml:"wake_phrase" mapstructure:"wake_phrase"`
	// WakeAliases lists extra literal spellings/phrases that also trigger the wake
	// word (for example, ["dunkin"] for Whisper transcription drift on "Duncan").
	WakeAliases []string `json:"wake_aliases,omitempty" toml:"wake_aliases" mapstructure:"wake_aliases"`
	// AlwaysRespond disables the wake-phrase gate so any spoken utterance dispatches
	// directly without saying the wake phrase first (free-conversation mode).
	AlwaysRespond bool `json:"always_respond" toml:"always_respond" mapstructure:"always_respond"`
	// SampleRate is the capture sample rate in Hz. 0 uses DefaultListenSampleRate.
	SampleRate int `json:"sample_rate,omitempty" toml:"sample_rate" mapstructure:"sample_rate"`
	// Channels is the capture channel count. 0 uses DefaultListenChannels (mono).
	Channels int `json:"channels,omitempty" toml:"channels" mapstructure:"channels"`
	// EnergyFloor is the VAD root-mean-square amplitude a frame must reach to be
	// voiced. 0 uses DefaultListenEnergyFloor.
	EnergyFloor int `json:"energy_floor,omitempty" toml:"energy_floor" mapstructure:"energy_floor"`
	// MinZeroCrossings is the VAD minimum sign changes a frame must contain to be
	// voiced, rejecting high-energy non-speech. 0 uses DefaultListenMinZeroCrossings.
	MinZeroCrossings int `json:"min_zero_crossings,omitempty" toml:"min_zero_crossings" mapstructure:"min_zero_crossings"`
	// HangoverFrames is how many silent frames are tolerated inside a speech run
	// before the segment closes, so a brief pause does not split an utterance.
	// 0 uses DefaultListenHangoverFrames.
	HangoverFrames int `json:"hangover_frames,omitempty" toml:"hangover_frames" mapstructure:"hangover_frames"`
	// RetryBackoffSeconds is the idle wait between capture retries (0 = default).
	RetryBackoffSeconds int `json:"retry_backoff_seconds,omitempty" toml:"retry_backoff_seconds" mapstructure:"retry_backoff_seconds"`
	// MaxSegmentSeconds caps one voiced run length (0 = default).
	MaxSegmentSeconds int `json:"max_segment_seconds,omitempty" toml:"max_segment_seconds" mapstructure:"max_segment_seconds"`
	// HandleTimeoutSeconds bounds one segment's transcribe-plus-dispatch so a hung
	// transcriber or a stalled pipeline run cannot block the capture loop forever.
	// 0 uses DefaultListenHandleTimeoutSeconds.
	HandleTimeoutSeconds int `json:"handle_timeout_seconds,omitempty" toml:"handle_timeout_seconds" mapstructure:"handle_timeout_seconds"`
	// STTBackend selects the local/cloud speech-to-text engine (empty = "local").
	STTBackend string `json:"stt_backend,omitempty" toml:"stt_backend" mapstructure:"stt_backend"`
	// AdaptiveTurnEnd extends VAD hangover on incomplete mid-clause pauses.
	AdaptiveTurnEnd bool `json:"adaptive_turn_end" toml:"adaptive_turn_end" mapstructure:"adaptive_turn_end"`
	// MidClauseHangoverMultiplier scales HangoverFrames when AdaptiveTurnEnd sees an incomplete clause.
	MidClauseHangoverMultiplier float64 `json:"mid_clause_hangover_multiplier,omitempty" toml:"mid_clause_hangover_multiplier" mapstructure:"mid_clause_hangover_multiplier"`
	// Authority sets default microphone turn authority ("external", "peer", or "operator").
	Authority string `json:"authority,omitempty" toml:"authority" mapstructure:"authority"`
	// Speaker configures local voiceprint speaker verification and per-tier authorities.
	Speaker ListenSpeakerConfig `json:"speaker" toml:"speaker" mapstructure:"speaker"`
	// Omni configures the optional full-duplex omni-modal sidecar (llama-omni-server / MiniCPM-o 5.5).
	Omni ListenOmniConfig `json:"omni" toml:"omni" mapstructure:"omni"`
	// NoReasoning disables hidden thinking on local hybrid-reasoning models for listen turns (default true).
	NoReasoning *bool `json:"no_reasoning,omitempty" toml:"no_reasoning" mapstructure:"no_reasoning"`
	// EyeTheme selects the Eyes visual theme ("auto", "serious", "robotic", or "friendly").
	EyeTheme string `json:"eye_theme,omitempty" toml:"eye_theme" mapstructure:"eye_theme"`
}

// EffectiveWakePhrase resolves the wake phrase.
func (c ListenConfig) EffectiveWakePhrase() string {
	if c.WakePhrase != "" {
		return c.WakePhrase
	}
	return DefaultListenWakePhrase
}

// EffectiveSampleRate resolves the capture sample rate (Hz).
func (c ListenConfig) EffectiveSampleRate() int {
	if c.SampleRate > 0 {
		return c.SampleRate
	}
	return DefaultListenSampleRate
}

// EffectiveChannels resolves the capture channel count.
func (c ListenConfig) EffectiveChannels() int {
	if c.Channels > 0 {
		return c.Channels
	}
	return DefaultListenChannels
}

// EffectiveEnergyFloor resolves the VAD energy floor.
func (c ListenConfig) EffectiveEnergyFloor() int {
	if c.EnergyFloor > 0 {
		return c.EnergyFloor
	}
	return DefaultListenEnergyFloor
}

// EffectiveMinZeroCrossings resolves the VAD minimum zero-crossings.
func (c ListenConfig) EffectiveMinZeroCrossings() int {
	if c.MinZeroCrossings > 0 {
		return c.MinZeroCrossings
	}
	return DefaultListenMinZeroCrossings
}

// EffectiveHangoverFrames resolves the VAD hangover.
func (c ListenConfig) EffectiveHangoverFrames() int {
	if c.HangoverFrames > 0 {
		return c.HangoverFrames
	}
	return DefaultListenHangoverFrames
}

// EffectiveRetryBackoff resolves the idle capture-retry backoff.
func (c ListenConfig) EffectiveRetryBackoff() time.Duration {
	seconds := c.RetryBackoffSeconds
	if seconds <= 0 {
		seconds = DefaultListenRetryBackoffSeconds
	}
	return time.Duration(seconds) * time.Second
}

// EffectiveMaxSegmentSeconds resolves the maximum voiced-run duration in seconds.
func (c ListenConfig) EffectiveMaxSegmentSeconds() int {
	if c.MaxSegmentSeconds > 0 {
		return c.MaxSegmentSeconds
	}
	return DefaultListenMaxSegmentSeconds
}

// EffectiveHandleTimeout resolves the per-segment timeout.
func (c ListenConfig) EffectiveHandleTimeout() time.Duration {
	seconds := c.HandleTimeoutSeconds
	if seconds <= 0 {
		seconds = DefaultListenHandleTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

// EffectiveSTTBackend resolves the listen loop's speech-to-text engine (default "local").
func (c ListenConfig) EffectiveSTTBackend() string {
	if c.STTBackend != "" {
		return c.STTBackend
	}
	return DefaultListenSTTBackend
}

// ChannelsConfig holds channel adapter settings.
// Rust parity: each channel has its own rich sub-struct with full configuration.
// Legacy flat fields are preserved for backwards compatibility.
type ChannelsConfig struct {
	// Telegram is the Telegram bot adapter config. Nil (section absent) leaves the channel off.
	Telegram *TelegramConfig `json:"telegram,omitempty" toml:"telegram" mapstructure:"telegram"`
	// WhatsApp is the WhatsApp Cloud API adapter config. Nil leaves the channel off.
	WhatsApp *WhatsAppConfig `json:"whatsapp,omitempty" toml:"whatsapp" mapstructure:"whatsapp"`
	// Discord is the Discord bot adapter config. Nil leaves the channel off.
	Discord *DiscordConfig `json:"discord,omitempty" toml:"discord" mapstructure:"discord"`
	// Slack is the Slack adapter config (Socket Mode, user or bot mode). Nil leaves the channel off.
	Slack *SlackConfig `json:"slack,omitempty" toml:"slack" mapstructure:"slack"`
	// Signal is the Signal messenger adapter config. Nil leaves the channel off.
	Signal *SignalConfig `json:"signal,omitempty" toml:"signal" mapstructure:"signal"`
	// Calendar is the calendar (CalDAV) adapter config. Nil leaves the channel off.
	Calendar *CalendarConfig `json:"calendar,omitempty" toml:"calendar" mapstructure:"calendar"`
	// Email is the email (IMAP/POP3/SMTP) adapter config. Nil leaves the channel off.
	Email *EmailConfig `json:"email,omitempty" toml:"email" mapstructure:"email"`
	// Voice is the legacy voice channel adapter config; new speech policy belongs in the
	// top-level [voice] section (VoiceRuntimeConfig). Nil leaves the channel off.
	Voice *VoiceConfig `json:"voice,omitempty" toml:"voice" mapstructure:"voice"`

	// StartupAnnouncements lists the channels on which to announce to the operator that
	// the agent is online when the daemon starts. Empty disables startup announcements.
	StartupAnnouncements []string `json:"startup_announcements,omitempty" toml:"startup_announcements" mapstructure:"startup_announcements"`

	// Legacy flat fields removed — keys come from keystore, channel tokens
	// are referenced via token_ref in per-channel configs.
}

// TelegramConfig holds Telegram bot adapter settings.
type TelegramConfig struct {
	// Enabled turns the Telegram adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// TokenRef names the keystore entry holding the bot token. Tokens are never read from the
	// environment or stored in config.
	TokenRef string `json:"token_ref,omitempty" toml:"token_ref" mapstructure:"token_ref"`
	// AllowedChatIDs restricts which Telegram chat ids may reach the agent. Empty allows none.
	AllowedChatIDs []int64 `json:"allowed_chat_ids,omitempty" toml:"allowed_chat_ids" mapstructure:"allowed_chat_ids"`
	// PollTimeoutSeconds is the long-poll timeout.
	PollTimeoutSeconds int `json:"poll_timeout_seconds" toml:"poll_timeout_seconds" mapstructure:"poll_timeout_seconds"`
	// WebhookSecret is the shared secret Telegram must present on webhook calls.
	WebhookSecret string `json:"webhook_secret,omitempty" toml:"webhook_secret" mapstructure:"webhook_secret"`
}

// WhatsAppConfig holds WhatsApp Cloud API adapter settings.
type WhatsAppConfig struct {
	// Enabled turns the WhatsApp adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// TokenRef names the keystore entry holding the Cloud API access token. Tokens are never
	// read from the environment or stored in config.
	TokenRef string `json:"token_ref,omitempty" toml:"token_ref" mapstructure:"token_ref"`
	// PhoneNumberID is the WhatsApp Cloud API phone-number id messages are sent from.
	PhoneNumberID string `json:"phone_number_id" toml:"phone_number_id" mapstructure:"phone_number_id"`
	// VerifyToken is the token Meta echoes during webhook verification.
	VerifyToken string `json:"verify_token" toml:"verify_token" mapstructure:"verify_token"`
	// AllowedNumbers restricts which sender numbers may reach the agent. Empty allows none.
	AllowedNumbers []string `json:"allowed_numbers,omitempty" toml:"allowed_numbers" mapstructure:"allowed_numbers"`
	// AppSecret is the Meta app secret used to verify the webhook signature. Without it,
	// webhooks are rejected unless allow_unsigned_webhooks is explicitly set.
	AppSecret string `json:"app_secret,omitempty" toml:"app_secret" mapstructure:"app_secret"`
	// AllowUnsignedWebhooks is an explicit INSECURE dev opt-out: accept webhooks
	// when no app_secret is set. Default false — validation fails closed.
	AllowUnsignedWebhooks bool `json:"allow_unsigned_webhooks,omitempty" toml:"allow_unsigned_webhooks" mapstructure:"allow_unsigned_webhooks"`
}

// DiscordConfig holds Discord bot adapter settings.
type DiscordConfig struct {
	// Enabled turns the Discord adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// TokenRef names the keystore entry holding the bot token. Tokens are never read from the
	// environment or stored in config.
	TokenRef string `json:"token_ref,omitempty" toml:"token_ref" mapstructure:"token_ref"`
	// AllowedGuildIDs restricts which guilds may reach the agent. Empty allows none.
	AllowedGuildIDs []string `json:"allowed_guild_ids,omitempty" toml:"allowed_guild_ids" mapstructure:"allowed_guild_ids"`
}

// SignalConfig holds Signal messenger adapter settings.
type SignalConfig struct {
	// Enabled turns the Signal adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// PhoneNumber is the registered Signal number the agent sends from.
	PhoneNumber string `json:"phone_number" toml:"phone_number" mapstructure:"phone_number"`
	// DaemonURL is the signal-cli daemon endpoint the adapter talks to.
	DaemonURL string `json:"daemon_url" toml:"daemon_url" mapstructure:"daemon_url"`
	// AllowedNumbers restricts which sender numbers may reach the agent. Empty allows none.
	AllowedNumbers []string `json:"allowed_numbers,omitempty" toml:"allowed_numbers" mapstructure:"allowed_numbers"`
}

// EmailConfig holds email (IMAP/POP3/SMTP) adapter settings.
type EmailConfig struct {
	// Enabled turns the email adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// IMAPHost is the IMAP server hostname used to receive mail.
	IMAPHost string `json:"imap_host" toml:"imap_host" mapstructure:"imap_host"`
	// IMAPPort is the IMAP server port.
	IMAPPort int `json:"imap_port" toml:"imap_port" mapstructure:"imap_port"`
	// IMAPSecurity selects the receive-path transport security: auto, tls, or plain. Auto uses
	// implicit TLS for conventional remote ports and plain sockets for local bridge-style
	// endpoints (e.g. Proton Bridge on 127.0.0.1).
	IMAPSecurity string `json:"imap_security,omitempty" toml:"imap_security" mapstructure:"imap_security"`
	// POP3Host is the POP3 server hostname, an alternative to IMAP for receiving mail.
	POP3Host string `json:"pop3_host,omitempty" toml:"pop3_host" mapstructure:"pop3_host"`
	// POP3Port is the POP3 server port (with pop3_host).
	POP3Port int `json:"pop3_port,omitempty" toml:"pop3_port" mapstructure:"pop3_port"`
	// POP3Security selects the POP3 transport security: auto, tls, or plain (with pop3_host).
	POP3Security string `json:"pop3_security,omitempty" toml:"pop3_security" mapstructure:"pop3_security"`
	// SMTPHost is the SMTP server hostname used to send mail.
	SMTPHost string `json:"smtp_host" toml:"smtp_host" mapstructure:"smtp_host"`
	// SMTPPort is the SMTP server port. 0 = auto (mail.DefaultSMTPPort, 587).
	SMTPPort int `json:"smtp_port" toml:"smtp_port" mapstructure:"smtp_port"`
	// SMTPSecurity selects the send-path transport security (auto, tls, plain,
	// starttls). Local bridges (e.g. Proton Bridge on 127.0.0.1) use starttls.
	SMTPSecurity string `json:"smtp_security,omitempty" toml:"smtp_security" mapstructure:"smtp_security"`
	// Username is the mailbox account name used for IMAP/POP3/SMTP auth. The password is never
	// stored here: it comes from the keystore.
	Username string `json:"username" toml:"username" mapstructure:"username"`
	// FromAddress is the envelope/from address outgoing mail is sent as.
	FromAddress string `json:"from_address" toml:"from_address" mapstructure:"from_address"`
	// AllowedSenders restricts which sender addresses may reach the agent. Empty allows none.
	AllowedSenders []string `json:"allowed_senders,omitempty" toml:"allowed_senders" mapstructure:"allowed_senders"`
	// AuthservID is the authserv-id of the receiving mail provider: the name that provider writes at
	// the start of the Authentication-Results header it adds to every message (for example
	// "mx.example.com"). Only the topmost Authentication-Results header carrying this id is read; every
	// other one is ignored. There is no default. When it is empty NO inbound sender is authenticated,
	// so inbound mail is always capped at Peer authority. A sender is authenticated only when the
	// provider reports DMARC pass with alignment AND a local DKIM signature also passes, so
	// dkim.enabled must be on as well.
	AuthservID string `json:"authserv_id,omitempty" toml:"authserv_id" mapstructure:"authserv_id"`
	// PollIntervalSecs is how often the mailbox is polled when IMAP IDLE is off. 0 = auto
	// (mail.DefaultPollIntervalSec, 30).
	PollIntervalSecs int `json:"poll_interval_seconds" toml:"poll_interval_seconds" mapstructure:"poll_interval_seconds"`
	// OAuth2TokenEnv names the environment variable holding an OAuth2 access token (with use_oauth2).
	OAuth2TokenEnv string `json:"oauth2_token_env,omitempty" toml:"oauth2_token_env" mapstructure:"oauth2_token_env"`
	// UseOAuth2 authenticates with an OAuth2 token instead of a password.
	UseOAuth2 bool `json:"use_oauth2" toml:"use_oauth2" mapstructure:"use_oauth2"`
	// OAuth2TokenURL is the provider token endpoint used to refresh the access token (with
	// use_oauth2), e.g. https://oauth2.googleapis.com/token or
	// https://login.microsoftonline.com/<tenant>/oauth2/v2.0/token. The refresh token comes
	// from the keystore (email_oauth2_refresh_token). Empty disables refresh.
	OAuth2TokenURL string `json:"oauth2_token_url,omitempty" toml:"oauth2_token_url" mapstructure:"oauth2_token_url"`
	// OAuth2ClientID is the OAuth client id the refresh is made for (with oauth2_token_url).
	// A client secret, when the provider needs one, comes from the keystore
	// (email_oauth2_client_secret).
	OAuth2ClientID string `json:"oauth2_client_id,omitempty" toml:"oauth2_client_id" mapstructure:"oauth2_client_id"`
	// Accounts adds more mailboxes, keyed by name, for the agent mail tools (the "account"
	// argument). The settings above are the primary account, named "default". Inbound
	// mail is read from the primary account only. A name must match
	// ^[a-z0-9][a-z0-9_-]{0,31}$; its secrets use the keystore keys email_<name>_password,
	// email_<name>_oauth2_token, email_<name>_oauth2_refresh_token and
	// email_<name>_oauth2_client_secret.
	Accounts map[string]EmailAccountConfig `json:"accounts,omitempty" toml:"accounts" mapstructure:"accounts"`
}

// EmailAccountConfig is one additional mailbox under channels.email.accounts. It holds
// connection settings only. The sender allowlist, polling and IDLE belong to the inbound
// channel, which reads the primary account only. The field meanings match EmailConfig.
type EmailAccountConfig struct {
	// IMAPHost is the IMAP server hostname of this account.
	IMAPHost string `json:"imap_host,omitempty" toml:"imap_host" mapstructure:"imap_host"`
	// IMAPPort is the IMAP server port.
	IMAPPort int `json:"imap_port,omitempty" toml:"imap_port" mapstructure:"imap_port"`
	// IMAPSecurity is auto, tls, plain or starttls.
	IMAPSecurity string `json:"imap_security,omitempty" toml:"imap_security" mapstructure:"imap_security"`
	// POP3Host is the POP3 server hostname.
	POP3Host string `json:"pop3_host,omitempty" toml:"pop3_host" mapstructure:"pop3_host"`
	// POP3Port is the POP3 server port.
	POP3Port int `json:"pop3_port,omitempty" toml:"pop3_port" mapstructure:"pop3_port"`
	// POP3Security is auto, tls, plain or starttls.
	POP3Security string `json:"pop3_security,omitempty" toml:"pop3_security" mapstructure:"pop3_security"`
	// SMTPHost is the SMTP server hostname of this account.
	SMTPHost string `json:"smtp_host,omitempty" toml:"smtp_host" mapstructure:"smtp_host"`
	// SMTPPort is the SMTP server port. 0 = auto (587).
	SMTPPort int `json:"smtp_port,omitempty" toml:"smtp_port" mapstructure:"smtp_port"`
	// SMTPSecurity is auto, tls, plain or starttls.
	SMTPSecurity string `json:"smtp_security,omitempty" toml:"smtp_security" mapstructure:"smtp_security"`
	// Username is the mailbox account name used for auth.
	Username string `json:"username,omitempty" toml:"username" mapstructure:"username"`
	// FromAddress is the address mail from this account is sent as.
	FromAddress string `json:"from_address,omitempty" toml:"from_address" mapstructure:"from_address"`
	// UseOAuth2 authenticates with an OAuth2 token instead of a password.
	UseOAuth2 bool `json:"use_oauth2,omitempty" toml:"use_oauth2" mapstructure:"use_oauth2"`
	// OAuth2TokenEnv names the environment variable holding an OAuth2 access token.
	OAuth2TokenEnv string `json:"oauth2_token_env,omitempty" toml:"oauth2_token_env" mapstructure:"oauth2_token_env"`
	// OAuth2TokenURL is the provider token endpoint used to refresh the access token.
	OAuth2TokenURL string `json:"oauth2_token_url,omitempty" toml:"oauth2_token_url" mapstructure:"oauth2_token_url"`
	// OAuth2ClientID is the OAuth client id the refresh is made for.
	OAuth2ClientID string `json:"oauth2_client_id,omitempty" toml:"oauth2_client_id" mapstructure:"oauth2_client_id"`
}

// EmailPrimaryAccountName is the name the agent mail tools use for the account configured
// directly under channels.email. It is reserved: no entry in Accounts may use it.
const EmailPrimaryAccountName = "default"

// emailAccountNamePattern bounds an account name to characters that are safe in a
// keystore key name and in a tool argument.
var emailAccountNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// VoiceRuntimeConfig holds centralized speech I/O runtime settings.
// Channels may provide transport audio, but STT/TTS backend selection and
// policy belong to the runtime voice service.
type VoiceRuntimeConfig struct {
	// Enabled enables runtime voice I/O.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// STTBackend is STT backend.
	STTBackend string `json:"stt_backend,omitempty" toml:"stt_backend" mapstructure:"stt_backend"`
	// TTSBackend is TTS backend.
	TTSBackend string `json:"tts_backend,omitempty" toml:"tts_backend" mapstructure:"tts_backend"`
	// STTModel is STT model.
	STTModel string `json:"stt_model,omitempty" toml:"stt_model" mapstructure:"stt_model"`
	// STTLocale is the BCP-47 recognizer locale (e.g. en-US, fr-FR) handed to the macOS on-device Speech helper's --locale flag. Only the macos_speech backend reads it; other backends ignore it. Empty means en-US.
	STTLocale string `json:"stt_locale,omitempty" toml:"stt_locale" mapstructure:"stt_locale"`
	// TTSModel is TTS model.
	TTSModel string `json:"tts_model,omitempty" toml:"tts_model" mapstructure:"tts_model"`
	// TTSVoice is TTS voice.
	TTSVoice string `json:"tts_voice,omitempty" toml:"tts_voice" mapstructure:"tts_voice"`
	// TTSPath is local TTS binary path.
	TTSPath string `json:"tts_path,omitempty" toml:"tts_path" mapstructure:"tts_path"`
	// APIBaseURL is voice API base URL.
	APIBaseURL string `json:"api_base_url,omitempty" toml:"api_base_url" mapstructure:"api_base_url"`
	// WhisperPath is whisper.cpp binary.
	WhisperPath string `json:"whisper_path,omitempty" toml:"whisper_path" mapstructure:"whisper_path"`
	// WhisperModelPath is whisper model file.
	WhisperModelPath string `json:"whisper_model_path,omitempty" toml:"whisper_model_path" mapstructure:"whisper_model_path"`
	// WhisperSidecarEnable turns on the roboticus-managed whisper.cpp sidecar
	// transcriber, provisioned from the pinned spec in the whisper_sidecar_* fields
	// below. This is a separate seam from WhisperPath/WhisperModelPath, which point at
	// an operator-supplied binary and model instead. When on, the sidecar IS the
	// transcriber and takes precedence over stt_backend; the daemon provisions the
	// pinned model, runs whisper-server on its own loopback port, and attests both that
	// model name and the SHA256 it MEASURED off the provisioned file. The transcriber
	// refuses to send audio to an endpoint that attests no artifact or a different one,
	// so a listener that is not serving the pinned model receives nothing.
	WhisperSidecarEnable bool `json:"whisper_sidecar_enable" toml:"whisper_sidecar_enable" mapstructure:"whisper_sidecar_enable"`
	// WhisperSidecarRepo is the HuggingFace repo id the pinned whisper sidecar model is
	// fetched from, e.g. "ggerganov/whisper.cpp" (with whisper_sidecar_enable).
	WhisperSidecarRepo string `json:"whisper_sidecar_repo,omitempty" toml:"whisper_sidecar_repo" mapstructure:"whisper_sidecar_repo"`
	// WhisperSidecarRevision is the immutable HuggingFace commit SHA (not a branch
	// name) the pinned whisper sidecar model is resolved at. Required unless
	// whisper_sidecar_url is set instead.
	WhisperSidecarRevision string `json:"whisper_sidecar_revision,omitempty" toml:"whisper_sidecar_revision" mapstructure:"whisper_sidecar_revision"`
	// WhisperSidecarFile is the file name within the repo for the pinned whisper
	// sidecar model.
	WhisperSidecarFile string `json:"whisper_sidecar_file,omitempty" toml:"whisper_sidecar_file" mapstructure:"whisper_sidecar_file"`
	// WhisperSidecarSHA256 is the lowercase hex SHA256 of the pinned whisper sidecar
	// model file's content, verified before the sidecar is allowed to serve it.
	WhisperSidecarSHA256 string `json:"whisper_sidecar_sha256,omitempty" toml:"whisper_sidecar_sha256" mapstructure:"whisper_sidecar_sha256"`
	// WhisperSidecarURL is the exact download URL for the pinned whisper sidecar
	// model, overriding the HuggingFace-derived resolve URL; an alternative to
	// whisper_sidecar_revision for sources addressed by a self-contained URL. The
	// sha256 pin still governs tamper-evidence either way.
	WhisperSidecarURL string `json:"whisper_sidecar_url,omitempty" toml:"whisper_sidecar_url" mapstructure:"whisper_sidecar_url"`
	// WhisperSidecarModelName is the exact model identifier the whisper sidecar names
	// in every transcript it produces, for forensic traceability.
	WhisperSidecarModelName string `json:"whisper_sidecar_model_name,omitempty" toml:"whisper_sidecar_model_name" mapstructure:"whisper_sidecar_model_name"`
	// WhisperSidecarExtraArgs appends additional raw CLI arguments to the bundled
	// whisper-server invocation after Roboticus's derived flags (for example ["--threads", "4"]
	// or ["--language", "en"]). Empty by default.
	WhisperSidecarExtraArgs []string `json:"whisper_sidecar_extra_args,omitempty" toml:"whisper_sidecar_extra_args" mapstructure:"whisper_sidecar_extra_args"`
	// FFmpegPath is ffmpeg binary.
	FFmpegPath string `json:"ffmpeg_path,omitempty" toml:"ffmpeg_path" mapstructure:"ffmpeg_path"`
	// StreamSentences enables sentence-by-sentence streaming TTS with 1-ahead prefetch.
	StreamSentences bool `json:"stream_sentences" toml:"stream_sentences" mapstructure:"stream_sentences"`
	// StreamMinChars sets the minimum rune length per streamed TTS sentence chunk (0 = DefaultVoiceStreamMinChars).
	StreamMinChars int `json:"stream_min_chars,omitempty" toml:"stream_min_chars" mapstructure:"stream_min_chars"`
	// SpeechStyle sets optional spoken cadence on voice/listen turns ("" = normal, "concise", "staccato").
	SpeechStyle string `json:"speech_style,omitempty" toml:"speech_style" mapstructure:"speech_style"`
	// InputDeviceID is input device.
	InputDeviceID string `json:"input_device_id,omitempty" toml:"input_device_id" mapstructure:"input_device_id"`
	// OutputDeviceID is output device.
	OutputDeviceID string `json:"output_device_id,omitempty" toml:"output_device_id" mapstructure:"output_device_id"`
	// SampleRate is sample rate.
	SampleRate int `json:"sample_rate,omitempty" toml:"sample_rate" mapstructure:"sample_rate"`
	// MinConfidence is min STT confidence.
	MinConfidence float64 `json:"min_confidence,omitempty" toml:"min_confidence" mapstructure:"min_confidence"`
}

// VoiceConfig holds legacy voice channel adapter settings.
// New speech policy should be configured through the top-level voice section.
type VoiceConfig struct {
	// Enabled turns the legacy voice channel adapter on. Prefer the top-level [voice] section.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// STTBackend selects the speech-to-text backend (legacy; superseded by [voice]).
	STTBackend string `json:"stt_backend,omitempty" toml:"stt_backend" mapstructure:"stt_backend"`
	// TTSBackend selects the text-to-speech backend (legacy; superseded by [voice]).
	TTSBackend string `json:"tts_backend,omitempty" toml:"tts_backend" mapstructure:"tts_backend"`
	// STTModel is the speech-to-text model name (legacy; superseded by [voice]).
	STTModel string `json:"stt_model,omitempty" toml:"stt_model" mapstructure:"stt_model"`
	// TTSModel is the text-to-speech model name (legacy; superseded by [voice]).
	TTSModel string `json:"tts_model,omitempty" toml:"tts_model" mapstructure:"tts_model"`
	// TTSVoice is the text-to-speech voice name (legacy; superseded by [voice]).
	TTSVoice string `json:"tts_voice,omitempty" toml:"tts_voice" mapstructure:"tts_voice"`
	// TTSPath is the local text-to-speech binary path (legacy; superseded by [voice]).
	TTSPath string `json:"tts_path,omitempty" toml:"tts_path" mapstructure:"tts_path"`
	// WhisperPath is the whisper.cpp binary path (legacy; superseded by [voice]).
	WhisperPath string `json:"whisper_path,omitempty" toml:"whisper_path" mapstructure:"whisper_path"`
	// WhisperModelPath is the whisper model file path (legacy; superseded by [voice]).
	WhisperModelPath string `json:"whisper_model_path,omitempty" toml:"whisper_model_path" mapstructure:"whisper_model_path"`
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
