package channelstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/mailruntime"
)

type Channel struct {
	Name       string `json:"name"`
	Platform   string `json:"platform"`
	Status     string `json:"status"`
	Connected  bool   `json:"connected"`
	Enabled    bool   `json:"enabled"`
	Configured bool   `json:"configured"`
	TokenRef   string `json:"token_ref,omitempty"`
	LastError  string `json:"last_error,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

type DeadLetter struct {
	ID            string   `json:"id"`
	Channel       string   `json:"channel"`
	Recipient     string   `json:"recipient"`
	Content       string   `json:"content"`
	Error         string   `json:"error,omitempty"`
	Attempts      int64    `json:"attempts"`
	MaxAttempts   int64    `json:"max_attempts"`
	NextRetryAt   string   `json:"next_retry_at"`
	CreatedAt     string   `json:"created_at"`
	RepairActions []string `json:"repair_actions"`
}

type DeadLetterSummary struct {
	Entries         []DeadLetter `json:"dead_letters"`
	Count           int64        `json:"count"`
	OldestCreatedAt string       `json:"oldest_created_at"`
}

func Channels(cfg *core.Config, ks *keystore.Keystore) []Channel {
	if cfg == nil {
		return nil
	}
	var channels []Channel
	hasKey := func(keystoreName string) bool {
		return strings.TrimSpace(keystoreName) != "" && ks != nil && ks.IsUnlocked() && ks.GetOrEmpty(keystoreName) != ""
	}
	add := func(name string, configured bool, enabled bool, tokenRef string, tokenRequired bool, connected bool) {
		if !configured {
			return
		}
		status := "disabled"
		detail := "Configured but disabled."
		if enabled && tokenRequired && strings.TrimSpace(tokenRef) == "" {
			status = "missing_token_ref"
			detail = "Enabled, but no token_ref is configured."
		} else if enabled && tokenRequired && !connected {
			status = "missing_secret"
			detail = fmt.Sprintf("Enabled, but secret %q is not available from the unlocked keystore.", tokenRef)
		} else if enabled {
			status = "configured"
			detail = "Configured and enabled. Live delivery is verified by channel activity, not this static health row."
		}
		channels = append(channels, Channel{
			Name:       name,
			Platform:   name,
			Status:     status,
			Connected:  enabled && connected,
			Enabled:    enabled,
			Configured: configured,
			TokenRef:   tokenRef,
			Detail:     detail,
		})
	}
	if cfg.Channels.Telegram != nil {
		// The daemon resolves the telegram token from the keystore under a fixed default
		// name (token_ref is not consulted), so the health row must check the SAME key —
		// otherwise it reports missing_token_ref for a channel that actually works (#17).
		key := channel.DefaultTelegramTokenKeystoreName
		add("telegram", true, cfg.Channels.Telegram.Enabled, key, true, hasKey(key))
	}
	if cfg.Channels.WhatsApp != nil {
		key := channel.DefaultWhatsAppTokenKeystoreName
		add("whatsapp", true, cfg.Channels.WhatsApp.Enabled, key, true, hasKey(key))
	}
	if cfg.Channels.Discord != nil {
		// Same fixed-keystore-name contract as telegram/whatsapp (#17): the runtime
		// resolves the discord token from a fixed keystore key (token_ref is not
		// consulted), so the health row must check that SAME key.
		key := channel.DefaultDiscordTokenKeystoreName
		add("discord", true, cfg.Channels.Discord.Enabled, key, true, hasKey(key))
	}
	if cfg.Channels.Slack != nil {
		// Slack needs two fixed keystore keys: the Web API token of the configured mode
		// (slack_user_token or slack_bot_token) and the app-level token for Socket Mode. The row
		// names the first key that is missing, so the operator sees which one. An unknown mode
		// names no key, which reads missing_secret; config validation reports the mode itself.
		key := channel.SlackTokenKeystoreName(cfg.Channels.Slack.Mode)
		if hasKey(key) && !hasKey(channel.DefaultSlackAppTokenKeystoreName) {
			key = channel.DefaultSlackAppTokenKeystoreName
		}
		add("slack", true, cfg.Channels.Slack.Enabled, key, true, hasKey(key))
	}
	add("signal", cfg.Channels.Signal != nil, cfg.Channels.Signal != nil && cfg.Channels.Signal.Enabled, "", false, true)
	if cfg.Channels.Email != nil {
		// The mail runtime resolves the email secret from a fixed keystore key
		// (mailruntime.SecretEmailPassword); route health through the SAME key so an
		// enabled-but-unconfigured mailbox reports missing_secret like every other
		// token-bearing channel, instead of a false "configured".
		key := mailruntime.SecretEmailPassword
		add("email", true, cfg.Channels.Email.Enabled, key, true, hasKey(key))
	}
	add("matrix", cfg.Matrix.Enabled, cfg.Matrix.Enabled, "", false, true)
	return channels
}

func ReadDeadLetters(ctx context.Context, store *db.Store, limit int) (DeadLetterSummary, error) {
	if store == nil {
		return DeadLetterSummary{}, nil
	}
	if limit <= 0 {
		limit = 50
	}
	rq := db.NewRouteQueries(store)
	rows, err := rq.ListDeadLetters(ctx, limit)
	if err != nil {
		if isMissingSchemaError(err) {
			return DeadLetterSummary{}, nil
		}
		return DeadLetterSummary{}, err
	}
	defer func() { _ = rows.Close() }()

	var summary DeadLetterSummary
	for rows.Next() {
		var entry DeadLetter
		var recipient, content string
		var nextRetryAt, createdAt int64
		var errMsg sql.NullString
		if err := rows.Scan(
			&entry.ID,
			&entry.Channel,
			&recipient,
			&content,
			&errMsg,
			&entry.Attempts,
			&entry.MaxAttempts,
			&nextRetryAt,
			&createdAt,
		); err != nil {
			return DeadLetterSummary{}, err
		}
		entry.Recipient = recipient
		entry.Content = content
		entry.NextRetryAt = db.EpochMsText(&nextRetryAt)
		entry.CreatedAt = db.EpochMsText(&createdAt)
		entry.RepairActions = []string{"replay", "discard", "quarantine"}
		if errMsg.Valid {
			entry.Error = errMsg.String
		}
		summary.Entries = append(summary.Entries, entry)
	}
	if err := rows.Err(); err != nil {
		return DeadLetterSummary{}, err
	}
	count, oldest, err := rq.DeadLetterSummary(ctx)
	if err != nil {
		if isMissingSchemaError(err) {
			return summary, nil
		}
		return DeadLetterSummary{}, err
	}
	summary.Count = count
	summary.OldestCreatedAt = oldest
	return summary, nil
}

func ReplayDeadLetter(ctx context.Context, store *db.Store, id string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("channels database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("dead-letter id is required")
	}
	replayed, err := db.NewDeliveryRepository(store).ReplayDeadLetter(ctx, id)
	if err != nil {
		return nil, err
	}
	if replayed == 0 {
		return nil, sql.ErrNoRows
	}
	return map[string]any{
		"id":     id,
		"status": "replayed",
		"note":   "dead-letter entry reset to pending; delivery worker will retry it through the registered channel adapter",
	}, nil
}

func isMissingSchemaError(err error) bool {
	return db.IsMissingRelation(err)
}
