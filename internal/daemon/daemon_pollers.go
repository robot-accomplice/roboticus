package daemon

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"

	"roboticus/internal/channel"
)

// discoverTelegramChatIDs extracts known Telegram chat IDs from existing
// sessions in the database. This bootstraps the allowlist from prior
// interactions so DenyOnEmpty works correctly without manual config.
func discoverTelegramChatIDs(store *db.Store) []int64 {
	rows, err := store.QueryContext(context.Background(),
		`SELECT DISTINCT scope_key FROM sessions WHERE scope_key LIKE '%telegram%'`)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[int64]bool)
	for rows.Next() {
		var scope string
		if rows.Scan(&scope) != nil {
			continue
		}
		// scope format: "peer:telegram:CHATID"
		parts := strings.SplitN(scope, ":", 3)
		if len(parts) >= 3 {
			if chatID, err := strconv.ParseInt(parts[2], 10, 64); err == nil {
				seen[chatID] = true
			}
		}
	}

	ids := make([]int64, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		log.Info().Ints64("chat_ids", ids).Msg("telegram: discovered allowed chat IDs from sessions")
	}
	return ids
}

// resolveChannelToken resolves a channel token from env var or keystore.
func resolveChannelToken(envName, keystoreName string, ks *core.Keystore) string {
	if envName != "" {
		if val := os.Getenv(envName); val != "" {
			return val
		}
	}
	if ks != nil && ks.IsUnlocked() {
		if val := ks.GetOrEmpty(keystoreName); val != "" {
			return val
		}
	}
	return ""
}

// runChannelPoller polls the named adapter for inbound messages in a loop,
// submitting each received message to the background worker as an inbound job.
func (d *Daemon) runChannelPoller(ctx context.Context, name string, interval time.Duration) {
	log.Info().Msgf("%s poller started", name)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	adapter := d.router.GetAdapter(name)
	if adapter == nil {
		log.Warn().Msgf("%s adapter not registered, poller exiting", name)
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			msg, err := adapter.Recv(ctx)
			if err != nil {
				log.Warn().Err(err).Msgf("%s recv error", name)
				continue
			}
			if msg == nil {
				continue
			}
			m := *msg
			d.bgWorker.Submit("inbound:"+name, func(bgCtx context.Context) {
				d.handleInbound(bgCtx, m)
			})
		}
	}
}

// runSignalPoller polls the Signal adapter for inbound messages in a loop.
func (d *Daemon) runSignalPoller(ctx context.Context) {
	d.runChannelPoller(ctx, "signal", 1*time.Second)
}

// runEmailPoller drains the email adapter buffer while the runtime-owned mail
// service performs IMAP/POP3 polling behind the adapter compatibility seam.
func (d *Daemon) runEmailPoller(ctx context.Context) {
	emailAdapter := d.router.GetAdapter("email")
	if emailAdapter == nil {
		log.Warn().Msg("email adapter not registered, poller exiting")
		return
	}
	if poller, ok := emailAdapter.(interface{ StartMailPoller(context.Context) error }); ok {
		d.bgWorker.Submit("email:mail-poller", func(bgCtx context.Context) {
			if err := poller.StartMailPoller(bgCtx); err != nil && bgCtx.Err() == nil {
				log.Warn().Err(err).Msg("mail poller exited")
			}
		})
	}

	d.runChannelPoller(ctx, "email", 30*time.Second)
}

// runDiscordGateway drives Discord's RECEIVE path.
//
// Discord does not poll: Recv drains a buffer that only the WebSocket gateway fills, so without
// this loop a registered discord adapter can SEND but never hears anything -- wired in
// appearance, half-dead in practice. ConnectGateway blocks until ctx is cancelled and
// auto-reconnects internally; it returning at all means the connection could not be established,
// which is worth saying out loud rather than exiting a goroutine in silence.
func (d *Daemon) runDiscordGateway(ctx context.Context) {
	adapter, ok := d.router.GetAdapter("discord").(*channel.DiscordAdapter)
	if !ok || adapter == nil {
		log.Warn().Msg("discord adapter not registered, gateway exiting")
		return
	}
	log.Info().Msg("discord gateway started")
	if err := adapter.ConnectGateway(ctx); err != nil && ctx.Err() == nil {
		log.Error().Err(err).Msg("discord gateway stopped: the adapter can send but will receive nothing")
	}
}
