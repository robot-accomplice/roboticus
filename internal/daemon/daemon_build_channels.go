// Code organization: part of package daemon, split from daemon_build.go
// (~500-line file cap, ~120-line function cap).
package daemon

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/calendarruntime"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/mail/maildb"
	"roboticus/internal/mailruntime"
)

// channelRegistrar is one channel's boot wiring, as data.
//
// The seven registrations used to be seven inline blocks in phaseChannels sharing
// no helper despite near-identical shapes, which is why the /admit parity gap
// (KOP-106 (#340)) was easy to introduce on three of them unnoticed: a per-adapter
// capability had to be added once per block, and nothing noticed when it was
// added once in total.
//
// enabled and register are also what makes the enabled-but-unwired report
// DERIVED rather than hand-listed. It used to be a literal four-name map, so
// email and whatsapp could fail to construct and never appear in it; a channel
// added to this table is covered by the report with no second edit.
type channelRegistrar struct {
	name string
	// enabled reports whether the operator asked for this channel at all. It reads the
	// config and nothing else, so a caller with no daemon can ask the same question:
	// sendableChannels uses it to decide whether to register channel_send, and
	// BuiltinToolNames needs that answer without a running daemon. Keep it that way.
	enabled func(cfg *core.Config) bool
	// register constructs the adapter and attaches it to whatever can carry a
	// message — the router, or (whatsapp) the webhook surface. false means the
	// channel is enabled but cannot deliver: a missing secret, a missing
	// endpoint, or a construction failure. The reason is logged at the point it
	// is known; the boot report only needs to know that it happened.
	register func(b *daemonBuilder) bool
}

// Registration order is the boot log's order, not a dependency: each entry
// touches only its own adapter.
//
// Each entry mirrors the Telegram shape: resolve the secret from the KEYSTORE
// (never config, never env), inherit the deny-on-empty-allowlist posture so an
// unconfigured allowlist fails CLOSED rather than admitting everyone, and
// register on the router — the only thing that can actually carry a message.
var channelRegistrars = []channelRegistrar{
	{
		name: "telegram",
		// The FLAG is the authority; the token is only a credential.
		//
		// This used to register on token presence alone and ignore channels.telegram.enabled
		// entirely, while statusview, workspacestate, channelstate and the mechanic all treated
		// that flag as the switch. Setting it false left Telegram fully live and every status
		// surface reporting it off -- an off switch that did not switch anything off, on the one
		// channel most likely to be carrying real conversations.
		//
		// A stored credential says nothing about whether the operator wants that channel live
		// right now (operator, 2026-07-23), so nothing here infers enablement from the keystore.
		// A token with the flag unset means OFF, said out loud at boot rather than guessed at.
		enabled:  func(cfg *core.Config) bool { return cfg.Channels.Telegram != nil && cfg.Channels.Telegram.Enabled },
		register: (*daemonBuilder).registerTelegram,
	},
	{
		name:     "whatsapp",
		enabled:  func(cfg *core.Config) bool { return cfg.Channels.WhatsApp != nil && cfg.Channels.WhatsApp.Enabled },
		register: (*daemonBuilder).registerWhatsApp,
	},
	{
		name:     "discord",
		enabled:  func(cfg *core.Config) bool { return cfg.Channels.Discord != nil && cfg.Channels.Discord.Enabled },
		register: (*daemonBuilder).registerDiscord,
	},
	{
		name:     "slack",
		enabled:  func(cfg *core.Config) bool { return cfg.Channels.Slack != nil && cfg.Channels.Slack.Enabled },
		register: (*daemonBuilder).registerSlack,
	},
	{
		name:     "signal",
		enabled:  func(cfg *core.Config) bool { return cfg.Channels.Signal != nil && cfg.Channels.Signal.Enabled },
		register: (*daemonBuilder).registerSignal,
	},
	{
		name:     "matrix",
		enabled:  func(cfg *core.Config) bool { return cfg.Matrix.Enabled },
		register: (*daemonBuilder).registerMatrix,
	},
	{
		name:     "a2a",
		enabled:  func(cfg *core.Config) bool { return cfg.A2A.Enabled },
		register: (*daemonBuilder).registerA2A,
	},
	{
		name:     "email",
		enabled:  func(cfg *core.Config) bool { return cfg.Channels.Email != nil && cfg.Channels.Email.Enabled },
		register: (*daemonBuilder).registerEmail,
	},
	{
		name:     "voice",
		enabled:  func(cfg *core.Config) bool { return cfg.Channels.Voice != nil && cfg.Channels.Voice.Enabled },
		register: (*daemonBuilder).registerVoice,
	},
	{
		name:     "calendar",
		enabled:  func(cfg *core.Config) bool { return cfg.Channels.Calendar != nil && cfg.Channels.Calendar.Enabled },
		register: (*daemonBuilder).registerCalendar,
	},
}

func (b *daemonBuilder) telegramToken() string {
	return resolveChannelToken("", channel.DefaultTelegramTokenKeystoreName, b.ks)
}

func (b *daemonBuilder) registerTelegram() bool {
	token := b.telegramToken()
	if token == "" {
		bootAdvisory("telegram is enabled but no bot token is in the keystore: adapter NOT registered", func() {
			log.Warn().Str("keystore_name", channel.DefaultTelegramTokenKeystoreName).
				Msg("telegram is enabled but no bot token is in the keystore: adapter NOT registered")
		})
		return false
	}
	// Discover allowed chat IDs from existing Telegram sessions in the DB,
	// augmented with any explicitly configured in rich config.
	allowedChatIDs := discoverTelegramChatIDs(b.store)
	pollTimeout := 5
	webhookSecret := ""
	if b.cfg.Channels.Telegram != nil {
		allowedChatIDs = append(allowedChatIDs, b.cfg.Channels.Telegram.AllowedChatIDs...)
		if b.cfg.Channels.Telegram.PollTimeoutSeconds > 0 {
			pollTimeout = b.cfg.Channels.Telegram.PollTimeoutSeconds
		}
		webhookSecret = b.cfg.Channels.Telegram.WebhookSecret
	}
	tgAdapter := channel.NewTelegramAdapter(channel.TelegramConfig{
		Token:          token,
		PollTimeout:    pollTimeout,
		AllowedChatIDs: allowedChatIDs,
		DenyOnEmpty:    b.cfg.Security.Filesystem.DenyOnEmptyAllowlist,
		WebhookSecret:  webhookSecret,
	})
	b.telegramWebhook = tgAdapter
	// Clear any stale webhook so getUpdates polling works.
	if err := tgAdapter.DeleteWebhook(context.Background()); err != nil {
		bootAdvisory("telegram: failed to delete the existing webhook (polling may conflict with it)", func() {
			log.Warn().Err(err).Msg("telegram: failed to delete webhook")
		})
	}
	b.router.Register(tgAdapter)
	log.Info().Msg("telegram adapter registered (polling mode)")
	return true
}

// WhatsApp delivers through the HTTP webhook surface rather than a router
// adapter, so "registered" here means the webhook handler exists.
func (b *daemonBuilder) registerWhatsApp() bool {
	b.whatsAppWebhook = channel.NewWhatsAppAdapter(channel.WhatsAppConfig{
		Token:                 resolveChannelToken("", channel.DefaultWhatsAppTokenKeystoreName, b.ks),
		PhoneNumberID:         b.cfg.Channels.WhatsApp.PhoneNumberID,
		VerifyToken:           b.cfg.Channels.WhatsApp.VerifyToken,
		AppSecret:             b.cfg.Channels.WhatsApp.AppSecret,
		AllowedNumbers:        b.cfg.Channels.WhatsApp.AllowedNumbers,
		DenyOnEmpty:           b.cfg.Security.Filesystem.DenyOnEmptyAllowlist,
		AllowUnsignedWebhooks: b.cfg.Channels.WhatsApp.AllowUnsignedWebhooks,
	})
	return b.whatsAppWebhook != nil
}

func (b *daemonBuilder) registerDiscord() bool {
	token := resolveChannelToken("", channel.DefaultDiscordTokenKeystoreName, b.ks)
	if token == "" {
		bootAdvisory("discord is enabled but no bot token is in the keystore: adapter NOT registered", func() {
			log.Warn().Str("keystore_name", channel.DefaultDiscordTokenKeystoreName).
				Msg("discord enabled but no bot token in the keystore: adapter NOT registered")
		})
		return false
	}
	b.router.Register(channel.NewDiscordAdapter(channel.DiscordConfig{
		Token:           token,
		AllowedGuildIDs: b.cfg.Channels.Discord.AllowedGuildIDs,
		DenyOnEmpty:     b.cfg.Security.Filesystem.DenyOnEmptyAllowlist,
		// The gateway IS the receive path (Recv drains a buffer only ConnectGateway
		// fills), so enabling discord means enabling it. The adapter keeps the flag for a
		// send-only bot; core exposes no such knob, and inventing one for a need nobody
		// has asked for would be speculative config surface.
		GatewayEnabled: true,
	}))
	log.Info().Msg("discord adapter registered")
	return true
}

func (b *daemonBuilder) registerSlack() bool {
	// Socket Mode needs two credentials: the Web API token of the configured mode (the EA's own
	// user token, or the bot token) and the app token that opens the socket. Either one missing
	// leaves a half-working channel, so both are required. There is no fallback to the other
	// mode's token: config validation already rejected a missing or unknown mode.
	mode := b.cfg.Channels.Slack.Mode
	tokenName := channel.SlackTokenKeystoreName(mode)
	tok := resolveChannelToken("", tokenName, b.ks)
	app := resolveChannelToken("", channel.DefaultSlackAppTokenKeystoreName, b.ks)
	for _, tok := range []struct{ name, value string }{
		{tokenName, tok},
		{channel.DefaultSlackAppTokenKeystoreName, app},
	} {
		name := tok.name
		if tok.value == "" {
			bootAdvisory("slack is enabled in "+mode+" mode but "+name+" is not in the keystore: adapter NOT registered", func() {
				log.Warn().Str("mode", mode).Str("keystore_name", name).
					Msg("slack enabled but a token is missing from the keystore: adapter NOT registered")
			})
			return false
		}
	}
	b.router.Register(channel.NewSlackAdapter(channel.SlackConfig{
		Mode:              mode,
		Token:             tok,
		AppToken:          app,
		AllowedChannelIDs: b.cfg.Channels.Slack.AllowedChannelIDs,
		AllowedUserIDs:    b.cfg.Channels.Slack.AllowedUserIDs,
	}, nil))
	log.Info().Str("mode", mode).Msg("slack adapter registered")
	return true
}

func (b *daemonBuilder) registerSignal() bool {
	// Signal carries no bot token: it talks to a local signal-cli JSON-RPC daemon, so the
	// daemon URL is the whole connection. Without it there is nothing to talk to.
	if strings.TrimSpace(b.cfg.Channels.Signal.DaemonURL) == "" {
		bootAdvisory("signal is enabled but channels.signal.daemon_url is empty: adapter NOT registered", func() {
			log.Warn().Msg("signal enabled but channels.signal.daemon_url is empty (signal-cli JSON-RPC endpoint): adapter NOT registered")
		})
		return false
	}
	b.router.Register(channel.NewSignalAdapter(channel.SignalConfig{
		PhoneNumber:    b.cfg.Channels.Signal.PhoneNumber,
		DaemonURL:      b.cfg.Channels.Signal.DaemonURL,
		AllowedNumbers: b.cfg.Channels.Signal.AllowedNumbers,
		DenyOnEmpty:    b.cfg.Security.Filesystem.DenyOnEmptyAllowlist,
	}))
	log.Info().Msg("signal adapter registered")
	return true
}

func (b *daemonBuilder) registerMatrix() bool {
	// resolveChannelToken's first argument is an ENV VAR NAME, not a token: matrix carries
	// access_token_env for exactly that. The inline access_token stays as the last resort so
	// an existing config keeps working (it is a secret in a config file, which is why config
	// is now written 0600).
	token := resolveChannelToken(b.cfg.Matrix.AccessTokenEnv, channel.DefaultMatrixTokenKeystoreName, b.ks)
	if token == "" {
		token = strings.TrimSpace(b.cfg.Matrix.AccessToken)
	}
	if token == "" {
		bootAdvisory("matrix is enabled but no access token is available: adapter NOT registered", func() {
			log.Warn().Str("keystore_name", channel.DefaultMatrixTokenKeystoreName).
				Msg("matrix enabled but no access token (keystore, access_token_env, or access_token): adapter NOT registered")
		})
		return false
	}
	matrixAdapter, err := channel.NewMatrixAdapter(channel.MatrixConfig{
		HomeserverURL: b.cfg.Matrix.HomeserverURL,
		AccessToken:   token,
		DeviceID:      b.cfg.Matrix.DeviceID,
		AllowedRooms:  b.cfg.Matrix.AllowedRooms,
		AutoJoin:      b.cfg.Matrix.AutoJoin,
		E2EEEnabled:   b.cfg.Matrix.E2EEEnabled,
		SyncTimeoutMs: b.cfg.Matrix.SyncTimeoutSeconds * 1000,
	})
	if err != nil {
		bootAdvisory("matrix adapter construction failed: NOT registered", func() {
			log.Warn().Err(err).Msg("matrix adapter construction failed: NOT registered")
		})
		return false
	}
	b.router.Register(matrixAdapter)
	log.Info().Msg("matrix adapter registered")
	return true
}

func (b *daemonBuilder) registerA2A() bool {
	// A2A is the agent-to-agent peer channel: it mints its own X25519 keypair and needs no
	// external secret or endpoint, so unlike the others there is nothing that can be missing.
	a2aAdapter, err := channel.NewA2AAdapter(channel.A2AConfig{
		MaxMessageSize:   b.cfg.A2A.MaxMessageSize,
		SessionTimeout:   b.cfg.A2A.SessionTimeoutSeconds,
		RateLimitPerPeer: b.cfg.A2A.RateLimitPerPeer,
		NonceTTL:         b.cfg.A2A.NonceTTLSeconds,
	})
	if err != nil {
		bootAdvisory("a2a adapter construction failed: NOT registered", func() {
			log.Warn().Err(err).Msg("a2a adapter construction failed: NOT registered")
		})
		return false
	}
	b.router.Register(a2aAdapter)
	bootAdvisory("a2a adapter registered, but it has no transport: it neither sends nor receives messages", func() {
		log.Warn().Msg("a2a adapter registered, but it has no transport: it neither sends nor receives messages")
	})
	return true
}

func (b *daemonBuilder) registerEmail() bool {
	emailCfg, err := mailruntime.ConfigFromCore(b.cfg.Channels.Email, b.ks)
	if err != nil {
		bootAdvisory("email adapter skipped: it will neither send nor receive", func() {
			log.Warn().Err(err).Msg("email adapter skipped")
		})
		return false
	}
	emailAdapter := channel.NewEmailAdapterFromMailConfig(emailCfg)
	// Sender authentication: an empty authserv_id authenticates nobody (fail closed), and the
	// local DKIM check needs dkim.enabled.
	emailAdapter.SetSenderAuth(b.cfg.Channels.Email.AuthservID, channel.NewDKIMVerifier(b.cfg.DKIM.Enabled))
	// Durable outbound dedup. Nil store leaves it off rather than half-on: a ledger that
	// cannot record anything would answer "not a duplicate" to everything, which is the
	// current behaviour wearing the name of a fix.
	if outbox := maildb.NewLedger(b.store); outbox != nil {
		emailAdapter.SetSendLedger(outbox)
	}
	// Durable thread model. Nil store keeps the in-memory default, which threads until restart.
	if threads := maildb.NewThreads(b.store, ""); threads != nil {
		emailAdapter.SetThreadStore(threads)
	}
	b.router.Register(emailAdapter)
	log.Info().Msg("email adapter registered")
	return true
}

// registerVoice always reports NOT wired, which is the truth: channel.VoiceAdapter
// is constructed nowhere outside its own tests, and the legacy
// [channels.voice] section is read by exactly one caller — the status view,
// which until now presented the flag as a live channel. Speech belongs to the
// top-level [voice] runtime section; the legacy channel is a config surface with
// no transport behind it, so an operator who sets it must be told rather than
// left to discover that nothing ever arrives.
func (b *daemonBuilder) registerVoice() bool {
	// bootAdvisory, NOT log.Warn: channel registration runs inside core.SuppressLogging, so a
	// log.Warn here is written into a disabled logger and reaches nobody (KOP-155 (#392)). An operator who set
	// channels.voice.enabled and is told nothing is left to discover by silence that no message can
	// ever arrive.
	bootAdvisory("channels.voice.enabled is set but the legacy voice CHANNEL has no adapter, so no message can "+
		"arrive on it: use the top-level [voice] section for speech", func() {
		log.Warn().Msg("channels.voice.enabled is set but the legacy voice CHANNEL has no adapter: use the top-level [voice] section for speech; no message can arrive on this channel")
	})
	return false
}

// registerCalendar builds the CalDAV runtime from [channels.calendar] and the keystore, and reports
// wired only when that succeeds (KOP-358). The tools are registered in registerBuiltinTools from the
// same calendarruntime.FromCore, so the boot report and the tool registry cannot disagree.
//
// Calendar is not a router adapter: no message arrives on it. "Wired" means the calendar tools can
// reach the server. The write tools are on the approval gate (effectiveGatedTools).
func (b *daemonBuilder) registerCalendar() bool {
	if _, err := calendarruntime.FromCore(b.cfg.Channels.Calendar, b.ks); err != nil {
		// bootAdvisory, NOT log.Warn: channel registration runs inside core.SuppressLogging, so a
		// log.Warn here is written into a disabled logger and reaches nobody (KOP-155 (#392)).
		msg := "channels.calendar.enabled is set but the calendar client cannot be built, so no event can be read or written: " + err.Error()
		bootAdvisory(msg, func() { log.Warn().Err(err).Msg("calendar client not built: no event can be read or written") })
		return false
	}
	b.calendarWired = true
	return true
}

// warnTelegramTokenWithoutFlag tells the operator, at boot, when a Telegram credential is present
// and the channel is switched off.
//
// It ADVISES; it does not act. The alternative -- treating a stored token as intent to run -- is
// exactly the inference this design refuses: a credential kept for later is not a request to be
// live now. But an operator upgrading from the version that registered on token alone would
// otherwise see Telegram simply stop with no explanation, so the reason is stated rather than left
// to be discovered.
func (b *daemonBuilder) warnTelegramTokenWithoutFlag() {
	if b.cfg.Channels.Telegram != nil && b.cfg.Channels.Telegram.Enabled {
		return
	}
	if b.telegramToken() == "" {
		return
	}
	bootAdvisory("a telegram bot token is in the keystore but channels.telegram.enabled is not true: telegram will NOT start",
		func() {
			log.Warn().Msg("a telegram bot token is in the keystore but channels.telegram.enabled is not true: " +
				"telegram will NOT start. Set enabled = true to run it; the token alone is a stored credential, not a request to go live.")
		})
}

// recoverStrandedDeliveries returns in-flight rows from a previous unclean
// shutdown to pending so they are retried rather than lost.
//
// IT MUST RUN AFTER channel.NewDeliveryQueue, and the dependency is invisible at the
// call site. That constructor is also the reader: recoverFromStore consumes one attempt
// for every row still marked in_flight, which is the ONLY bound on a send that crashed
// mid-flight. This statement erases exactly that marker, so running it first leaves the
// reader unable to tell a crashed send from an ordinary pending one: the attempt is never
// charged, max_attempts is never reached, and the recipient gets the message again on
// every boot. v1.6.0 had the order right; e707b787 inverted it the day after that tag,
// while extracting this statement into the method you are reading. Pinned by
// TestPhaseChannels_ConstructsTheQueueBeforeRecoveringStrandedRows.
func (b *daemonBuilder) recoverStrandedDeliveries() {
	// next_retry_at is INTEGER epoch ms (migration 198). The stranded row becomes due 30 seconds
	// from now: that cool-off is why this statement sets the time at all. Before 198 the column
	// was TEXT, and a datetime() stamp here read back as the zero time, which dropped the cool-off.
	recovered, err := b.store.ExecContext(context.Background(),
		`UPDATE delivery_queue SET status = 'pending', next_retry_at = CAST((unixepoch('subsec') + 30) * 1000 AS INTEGER) WHERE status = 'in_flight'`)
	if err != nil {
		bootAdvisory("delivery queue: failed to recover stranded in-flight messages", func() {
			log.Warn().Err(err).Msg("delivery queue: failed to recover stranded in-flight messages")
		})
		return
	}
	if n, _ := recovered.RowsAffected(); n > 0 {
		bootAdvisory(fmt.Sprintf("delivery queue: recovered %d stranded in-flight message(s)", n), func() {
			log.Warn().Int64("recovered", n).Msg("delivery queue: recovered stranded in-flight messages")
		})
	}
}

// reportChannelStatus prints what can actually carry a message, and names the
// gap out loud for anything the operator enabled that cannot.
//
// "Active" means REGISTERED ON THE ROUTER, not merely enabled in config. This
// list used to be rebuilt from the config flags, so a channel the operator
// enabled was reported active even when no adapter for it was ever constructed.
// The contradiction was printed in adjacent lines: "active: telegram, discord,
// signal" directly above "adapters registered: 1". The router is the only thing
// that knows what can actually carry a message, so ask it.
//
// web and whatsapp are listed separately because they are served by the
// HTTP/webhook surface rather than a router adapter — genuinely reachable, just
// not through this registry.
func (b *daemonBuilder) reportChannelStatus(enabledButUnwired []string) {
	activeChannels := []string{"web"}
	if b.whatsAppWebhook != nil {
		activeChannels = append(activeChannels, "whatsapp")
	}
	if b.calendarWired {
		activeChannels = append(activeChannels, "calendar")
	}
	for name := range b.router.Adapters() {
		activeChannels = append(activeChannels, name)
	}
	sort.Strings(activeChannels)

	bootStep(8, bootSteps, "Channel adapters ready")
	bootDetail("active", strings.Join(activeChannels, ", "))
	if len(enabledButUnwired) > 0 {
		bootDetail("enabled but NOT wired (will not deliver)", strings.Join(enabledButUnwired, ", "))
		bootAdvisory("these channels are enabled in config but have no adapter wired: "+strings.Join(enabledButUnwired, ", "),
			func() {
				log.Warn().Strs("channels", enabledButUnwired).
					Msg("these channels are enabled in config but have no adapter wired: they cannot send or receive")
			})
	}
}
