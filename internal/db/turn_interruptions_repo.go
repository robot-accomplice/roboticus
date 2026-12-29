package db

import (
	"context"
	"fmt"
)

// InterruptedTurnRow captures the recovery-relevant fields of a turn_interruptions row (KOP-397).
type InterruptedTurnRow struct {
	ID                   string
	TurnID               string
	SessionID            string
	Channel              string
	ReplyRecipient       string
	InputContent         string
	SideEffectsCommitted string
	Reason               string
	CreatedAt            string
}

// ListPendingInterruptedTurnNotices returns recent interrupted channel turns that have not
// yet had a restart-recovery notice delivered to the user (KOP-397).
func (s *Store) ListPendingInterruptedTurnNotices(ctx context.Context, maxAgeHours int) ([]InterruptedTurnRow, error) {
	if s == nil {
		return nil, nil
	}
	if maxAgeHours <= 0 {
		maxAgeHours = 24
	}
	window := fmt.Sprintf("-%d hours", maxAgeHours)
	rows, err := s.QueryContext(ctx,
		`SELECT id, turn_id, session_id,
		        COALESCE(channel, ''), COALESCE(reply_recipient, ''),
		        COALESCE(input_content, ''), COALESCE(side_effects_committed, ''),
		        reason, created_at
		 FROM turn_interruptions
		 WHERE COALESCE(notice_sent_at, '') = ''
		   AND COALESCE(channel, '') != ''
		   AND COALESCE(reply_recipient, '') != ''
		   AND created_at >= datetime('now', ?)
		 ORDER BY created_at ASC
		 LIMIT 50`, window)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []InterruptedTurnRow
	for rows.Next() {
		var r InterruptedTurnRow
		if err := rows.Scan(
			&r.ID, &r.TurnID, &r.SessionID,
			&r.Channel, &r.ReplyRecipient,
			&r.InputContent, &r.SideEffectsCommitted,
			&r.Reason, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkInterruptedTurnNotified stamps notice_sent_at on a turn_interruptions row so the
// recovery notice is delivered at most once across restarts.
func (s *Store) MarkInterruptedTurnNotified(ctx context.Context, id string) error {
	if s == nil || id == "" {
		return nil
	}
	_, err := s.ExecContext(ctx,
		`UPDATE turn_interruptions SET notice_sent_at = datetime('now') WHERE id = ?`, id)
	return err
}
