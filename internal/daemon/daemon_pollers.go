package daemon

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/keystore"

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
func resolveChannelToken(envName, keystoreName string, ks *keystore.Keystore) string {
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
			// See runChannelListener: no Recv once shutdown begins, so no message is taken off
			// the wire only to be dropped by the draining worker.
			if d.stopping.Load() {
				return
			}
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
		// A long-lived loop belongs on the daemon's own WaitGroup, NOT on bgWorker.
		//
		// bgWorker.Submit counts the task into a WaitGroup that Drain blocks on, and cancels the
		// worker context only AFTER that wait returns. StartMailPoller returns only when its
		// context is cancelled, so submitting it there made the drain's completion signal
		// unreachable: every graceful shutdown of a mail-enabled install burned the full
		// bgWorkerDrainTimeout and then logged "background worker drain timed out" -- a WARN
		// whose documented meaning is that queued work, possibly an inbound message already
		// taken off the wire, was discarded. The clean-drain branch was dead code and the
		// warning was desensitized on every clean stop, which is how a real one would be missed.
		//
		// d.wg is where the signal, discord, and treasury loops already live: cancelled with the
		// daemon context and waited on by the daemon's own shutdown, with no bounded queue and
		// no drain deadline to starve.
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			if err := poller.StartMailPoller(ctx); err != nil && ctx.Err() == nil {
				log.Warn().Err(err).Msg("mail poller exited")
			}
		}()
	}

	d.runChannelPoller(ctx, "email", 30*time.Second)
}

// runSlackSocket drives Slack's RECEIVE path. Like Discord, Recv drains a buffer that only the
// Socket Mode loop fills. RunSocket reconnects by itself, so a return before ctx ends means the
// adapter could not start at all.
func (d *Daemon) runSlackSocket(ctx context.Context) {
	adapter, ok := d.router.GetAdapter("slack").(*channel.SlackAdapter)
	if !ok || adapter == nil {
		log.Warn().Msg("slack adapter not registered, socket mode exiting")
		return
	}
	log.Info().Msg("slack socket mode started")
	if err := adapter.RunSocket(ctx); err != nil && ctx.Err() == nil {
		log.Error().Err(err).Msg("slack socket mode stopped: the adapter can send but will receive nothing")
	}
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
