package db

import (
	"context"
	"database/sql"
	"strings"
)

// AdmitChat records that an operator admitted a channel chat/group so the bot may operate
// in it (F18 in-chat group onboarding). Idempotent: re-admitting the same chat keeps the
// original admitting operator. It is an admission record, not an authority record.
func (r *RBACRepository) AdmitChat(ctx context.Context, channel, chatID, admittedBy string) error {
	channel = strings.TrimSpace(channel)
	chatID = strings.TrimSpace(chatID)
	if channel == "" || chatID == "" {
		return nil
	}
	return r.rbacWrite(ctx, func(q Querier) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO rbac_admitted_chats (channel, chat_id, admitted_by, created_at)
			 VALUES (?, ?, ?, datetime('now'))
			 ON CONFLICT(channel, chat_id) DO NOTHING`,
			channel, chatID, strings.TrimSpace(admittedBy))
		return err
	})
}

// RevokeChatAdmission removes a chat's admission (an operator un-admits a group).
func (r *RBACRepository) RevokeChatAdmission(ctx context.Context, channel, chatID string) error {
	return r.rbacWrite(ctx, func(q Querier) error {
		_, err := q.ExecContext(ctx,
			`DELETE FROM rbac_admitted_chats WHERE channel = ? AND chat_id = ?`,
			strings.TrimSpace(channel), strings.TrimSpace(chatID))
		return err
	})
}

// IsChatAdmitted reports whether a chat has been admitted for a channel. It is the live
// gate the connector consults in addition to the static config allowlist. A nil/absent row
// is a clean false (not admitted), never an error the gate would fail-open on.
func (r *RBACRepository) IsChatAdmitted(ctx context.Context, channel, chatID string) (bool, error) {
	channel = strings.TrimSpace(channel)
	chatID = strings.TrimSpace(chatID)
	if channel == "" || chatID == "" {
		return false, nil
	}
	var one int
	err := r.q.QueryRowContext(ctx,
		`SELECT 1 FROM rbac_admitted_chats WHERE channel = ? AND chat_id = ? LIMIT 1`,
		channel, chatID).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// ListAdmittedChats returns the admitted chat ids for a channel (newest first), for the
// dashboard/CLI to show which groups were onboarded in-chat vs the config allowlist.
func (r *RBACRepository) ListAdmittedChats(ctx context.Context, channel string) ([]string, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT chat_id FROM rbac_admitted_chats WHERE channel = ? ORDER BY created_at DESC`,
		strings.TrimSpace(channel))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
