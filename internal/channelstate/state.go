package channelstate

import (
	"context"
	"database/sql"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

type Channel struct {
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Status    string `json:"status"`
	Connected bool   `json:"connected"`
	LastError string `json:"last_error,omitempty"`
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

func Channels(cfg *core.Config, ks *core.Keystore) []Channel {
	if cfg == nil {
		return nil
	}
	var channels []Channel
	hasKey := func(keystoreName string) bool {
		return ks != nil && ks.IsUnlocked() && ks.GetOrEmpty(keystoreName) != ""
	}
	add := func(name string, configured bool, enabled bool, connected bool) {
		if !configured {
			return
		}
		status := "configured_disabled"
		if enabled {
			status = "configured_enabled_live_unknown"
		}
		channels = append(channels, Channel{
			Name:      name,
			Platform:  name,
			Status:    status,
			Connected: enabled && connected,
		})
	}
	add("telegram", cfg.Channels.Telegram != nil, cfg.Channels.Telegram != nil && cfg.Channels.Telegram.Enabled, hasKey("telegram_bot_token"))
	add("whatsapp", cfg.Channels.WhatsApp != nil, cfg.Channels.WhatsApp != nil && cfg.Channels.WhatsApp.Enabled, hasKey("whatsapp_api_token"))
	add("discord", cfg.Channels.Discord != nil, cfg.Channels.Discord != nil && cfg.Channels.Discord.Enabled, hasKey("discord_bot_token"))
	add("signal", cfg.Channels.Signal != nil, cfg.Channels.Signal != nil && cfg.Channels.Signal.Enabled, true)
	add("email", cfg.Channels.Email != nil, cfg.Channels.Email != nil && cfg.Channels.Email.Enabled, true)
	add("matrix", cfg.Matrix.Enabled, cfg.Matrix.Enabled, true)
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
		var recipient, content, nextRetryAt, createdAt string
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
		entry.NextRetryAt = nextRetryAt
		entry.CreatedAt = createdAt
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

func isMissingSchemaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column")
}
