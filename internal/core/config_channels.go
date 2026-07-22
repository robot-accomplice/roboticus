package core

// ChannelsConfig holds channel adapter settings.
// Rust parity: each channel has its own rich sub-struct with full configuration.
// Legacy flat fields are preserved for backwards compatibility.
type ChannelsConfig struct {
	// Rich per-channel configs (Rust parity: runtime_core.rs).
	Telegram *TelegramConfig `json:"telegram,omitempty" toml:"telegram" mapstructure:"telegram"`
	WhatsApp *WhatsAppConfig `json:"whatsapp,omitempty" toml:"whatsapp" mapstructure:"whatsapp"`
	Discord  *DiscordConfig  `json:"discord,omitempty" toml:"discord" mapstructure:"discord"`
	Signal   *SignalConfig   `json:"signal,omitempty" toml:"signal" mapstructure:"signal"`
	Email    *EmailConfig    `json:"email,omitempty" toml:"email" mapstructure:"email"`
	Voice    *VoiceConfig    `json:"voice,omitempty" toml:"voice" mapstructure:"voice"`

	// StartupAnnouncements lists the channels on which to announce to the operator that
	// the agent is online when the daemon starts. Empty disables startup announcements.
	StartupAnnouncements []string `json:"startup_announcements,omitempty" toml:"startup_announcements" mapstructure:"startup_announcements"`

	// Legacy flat fields removed — keys come from keystore, channel tokens
	// are referenced via token_ref in per-channel configs.
}

// TelegramConfig holds Telegram bot adapter settings.
type TelegramConfig struct {
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// TokenEnv removed — tokens come from keystore via token_ref.
	TokenRef           string  `json:"token_ref,omitempty" toml:"token_ref" mapstructure:"token_ref"`
	AllowedChatIDs     []int64 `json:"allowed_chat_ids,omitempty" toml:"allowed_chat_ids" mapstructure:"allowed_chat_ids"`
	PollTimeoutSeconds int     `json:"poll_timeout_seconds" toml:"poll_timeout_seconds" mapstructure:"poll_timeout_seconds"`
	WebhookMode        bool    `json:"webhook_mode" toml:"webhook_mode" mapstructure:"webhook_mode"`
	WebhookPath        string  `json:"webhook_path,omitempty" toml:"webhook_path" mapstructure:"webhook_path"`
	WebhookSecret      string  `json:"webhook_secret,omitempty" toml:"webhook_secret" mapstructure:"webhook_secret"`
}

// WhatsAppConfig holds WhatsApp Cloud API adapter settings.
type WhatsAppConfig struct {
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// TokenEnv removed — tokens come from keystore via token_ref.
	TokenRef       string   `json:"token_ref,omitempty" toml:"token_ref" mapstructure:"token_ref"`
	PhoneNumberID  string   `json:"phone_number_id" toml:"phone_number_id" mapstructure:"phone_number_id"`
	VerifyToken    string   `json:"verify_token" toml:"verify_token" mapstructure:"verify_token"`
	AllowedNumbers []string `json:"allowed_numbers,omitempty" toml:"allowed_numbers" mapstructure:"allowed_numbers"`
	AppSecret      string   `json:"app_secret,omitempty" toml:"app_secret" mapstructure:"app_secret"`
	// AllowUnsignedWebhooks is an explicit INSECURE dev opt-out: accept webhooks
	// when no app_secret is set. Default false — validation fails closed.
	AllowUnsignedWebhooks bool `json:"allow_unsigned_webhooks,omitempty" toml:"allow_unsigned_webhooks" mapstructure:"allow_unsigned_webhooks"`
}

// DiscordConfig holds Discord bot adapter settings.
type DiscordConfig struct {
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// TokenEnv removed — tokens come from keystore via token_ref.
	TokenRef        string   `json:"token_ref,omitempty" toml:"token_ref" mapstructure:"token_ref"`
	ApplicationID   string   `json:"application_id" toml:"application_id" mapstructure:"application_id"`
	AllowedGuildIDs []string `json:"allowed_guild_ids,omitempty" toml:"allowed_guild_ids" mapstructure:"allowed_guild_ids"`
}

// SignalConfig holds Signal messenger adapter settings.
type SignalConfig struct {
	Enabled        bool     `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	PhoneNumber    string   `json:"phone_number" toml:"phone_number" mapstructure:"phone_number"`
	DaemonURL      string   `json:"daemon_url" toml:"daemon_url" mapstructure:"daemon_url"`
	AllowedNumbers []string `json:"allowed_numbers,omitempty" toml:"allowed_numbers" mapstructure:"allowed_numbers"`
}

// EmailConfig holds email (IMAP/POP3/SMTP) adapter settings.
type EmailConfig struct {
	Enabled  bool   `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	IMAPHost string `json:"imap_host" toml:"imap_host" mapstructure:"imap_host"`
	IMAPPort int    `json:"imap_port" toml:"imap_port" mapstructure:"imap_port"`
	// Security modes: auto, tls, plain. Auto uses implicit TLS for conventional
	// remote ports and plain sockets for local bridge-style endpoints.
	IMAPSecurity string `json:"imap_security,omitempty" toml:"imap_security" mapstructure:"imap_security"`
	POP3Host     string `json:"pop3_host,omitempty" toml:"pop3_host" mapstructure:"pop3_host"`
	POP3Port     int    `json:"pop3_port,omitempty" toml:"pop3_port" mapstructure:"pop3_port"`
	POP3Security string `json:"pop3_security,omitempty" toml:"pop3_security" mapstructure:"pop3_security"`
	SMTPHost     string `json:"smtp_host" toml:"smtp_host" mapstructure:"smtp_host"`
	SMTPPort     int    `json:"smtp_port" toml:"smtp_port" mapstructure:"smtp_port"`
	// SMTPSecurity selects the send-path transport security (auto, tls, plain,
	// starttls). Local bridges (e.g. Proton Bridge on 127.0.0.1) use starttls.
	SMTPSecurity string `json:"smtp_security,omitempty" toml:"smtp_security" mapstructure:"smtp_security"`
	Username     string `json:"username" toml:"username" mapstructure:"username"`
	// PasswordEnv removed — passwords come from keystore.
	FromAddress      string   `json:"from_address" toml:"from_address" mapstructure:"from_address"`
	AllowedSenders   []string `json:"allowed_senders,omitempty" toml:"allowed_senders" mapstructure:"allowed_senders"`
	PollIntervalSecs int      `json:"poll_interval_seconds" toml:"poll_interval_seconds" mapstructure:"poll_interval_seconds"`
	OAuth2TokenEnv   string   `json:"oauth2_token_env,omitempty" toml:"oauth2_token_env" mapstructure:"oauth2_token_env"`
	UseOAuth2        bool     `json:"use_oauth2" toml:"use_oauth2" mapstructure:"use_oauth2"`
	IMAPIdleEnabled  bool     `json:"imap_idle_enabled" toml:"imap_idle_enabled" mapstructure:"imap_idle_enabled"`
}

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
	// FFmpegPath is ffmpeg binary.
	FFmpegPath string `json:"ffmpeg_path,omitempty" toml:"ffmpeg_path" mapstructure:"ffmpeg_path"`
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
	Enabled          bool   `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	STTBackend       string `json:"stt_backend,omitempty" toml:"stt_backend" mapstructure:"stt_backend"`
	TTSBackend       string `json:"tts_backend,omitempty" toml:"tts_backend" mapstructure:"tts_backend"`
	STTModel         string `json:"stt_model,omitempty" toml:"stt_model" mapstructure:"stt_model"`
	TTSModel         string `json:"tts_model,omitempty" toml:"tts_model" mapstructure:"tts_model"`
	TTSVoice         string `json:"tts_voice,omitempty" toml:"tts_voice" mapstructure:"tts_voice"`
	TTSPath          string `json:"tts_path,omitempty" toml:"tts_path" mapstructure:"tts_path"`
	WhisperPath      string `json:"whisper_path,omitempty" toml:"whisper_path" mapstructure:"whisper_path"`
	WhisperModelPath string `json:"whisper_model_path,omitempty" toml:"whisper_model_path" mapstructure:"whisper_model_path"`
}
