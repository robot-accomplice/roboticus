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

// runSignalPoller polls the Signal adapter for inbound messages in a loop.
func (d *Daemon) runSignalPoller(ctx context.Context) {
	log.Info().Msg("signal poller started")
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	signalAdapter := d.router.GetAdapter("signal")
	if signalAdapter == nil {
		log.Warn().Msg("signal adapter not registered, poller exiting")
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			msg, err := signalAdapter.Recv(ctx)
			if err != nil {
				log.Warn().Err(err).Msg("signal recv error")
				continue
			}
			if msg == nil {
				continue
			}
			m := *msg
			d.bgWorker.Submit("inbound:signal", func(bgCtx context.Context) {
				d.handleInbound(bgCtx, m)
			})
		}
	}
}

// runEmailPoller drains the email adapter buffer while the runtime-owned mail
// service performs IMAP/POP3 polling behind the adapter compatibility seam.
func (d *Daemon) runEmailPoller(ctx context.Context) {
	log.Info().Msg("email poller started")
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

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

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			msg, err := emailAdapter.Recv(ctx)
			if err != nil {
				log.Warn().Err(err).Msg("email recv error")
				continue
			}
			if msg == nil {
				continue
			}
			m := *msg
			d.bgWorker.Submit("inbound:email", func(bgCtx context.Context) {
				d.handleInbound(bgCtx, m)
			})
		}
	}
}
