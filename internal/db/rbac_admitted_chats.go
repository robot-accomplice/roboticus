package db

import (
	"context"
	"database/sql"
	"strings"
)

// AdmittedChat is one admission record: which chat, who admitted it, and when — so the
// admitter/timestamp columns are READABLE for the operator surface and RCA (not write-only).
type AdmittedChat struct {
	ChatID     string
	AdmittedBy string
	CreatedAt  string
}

// AdmitChat records that an operator admitted a channel chat/group so the bot may operate
// in it (F18 in-chat group onboarding). Idempotent: re-admitting keeps the original admitter.
// It is an admission record, not an authority record. A NEW admission appends an
// rbac_audit_events row (action=admit_chat) in the same transaction, mirroring the /grant
// path, so "who admitted group X, and when" is answerable from recorded state (Rule 14).
func (r *RBACRepository) AdmitChat(ctx context.Context, channel, chatID, admittedBy string) error {
	channel = strings.TrimSpace(channel)
	chatID = strings.TrimSpace(chatID)
	if channel == "" || chatID == "" {
		return nil
	}
	return r.rbacWrite(ctx, func(q Querier) error {
		res, err := q.ExecContext(ctx,
			`INSERT INTO rbac_admitted_chats (channel, chat_id, admitted_by, created_at)
			 VALUES (?, ?, ?, datetime('now'))
			 ON CONFLICT(channel, chat_id) DO NOTHING`,
			channel, chatID, strings.TrimSpace(admittedBy))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil // idempotent re-admit; nothing changed, so no audit row
		}
		return appendAudit(ctx, q, rbacAuditAdmitChat, "", "admitted_chat:"+channel, "", chatID, strings.TrimSpace(admittedBy))
	})
}

// RevokeChatAdmission removes a chat's admission (an operator un-admits a group), auditing
// the revocation (action=revoke_chat) when a row was actually removed. actor is the operator
// who revoked it.
func (r *RBACRepository) RevokeChatAdmission(ctx context.Context, channel, chatID, actor string) error {
	channel = strings.TrimSpace(channel)
	chatID = strings.TrimSpace(chatID)
	if channel == "" || chatID == "" {
		return nil
	}
	return r.rbacWrite(ctx, func(q Querier) error {
		res, err := q.ExecContext(ctx,
			`DELETE FROM rbac_admitted_chats WHERE channel = ? AND chat_id = ?`,
			channel, chatID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		return appendAudit(ctx, q, rbacAuditRevokeChat, "", "admitted_chat:"+channel, chatID, "", strings.TrimSpace(actor))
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

// ListAdmittedChats returns the admitted chats for a channel (newest first) WITH their
// admitter and timestamp, for the operator CLI to show + audit which groups were onboarded
// in-chat vs the config allowlist.
func (r *RBACRepository) ListAdmittedChats(ctx context.Context, channel string) ([]AdmittedChat, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT chat_id, admitted_by, created_at FROM rbac_admitted_chats WHERE channel = ? ORDER BY created_at DESC`,
		strings.TrimSpace(channel))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AdmittedChat
	for rows.Next() {
		var a AdmittedChat
		if err := rows.Scan(&a.ChatID, &a.AdmittedBy, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
