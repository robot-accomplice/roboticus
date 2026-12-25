package db

import (
	"context"
	"database/sql"
	"strings"

	"github.com/google/uuid"
)

// MechanicAuditEntry records one applied or failed mechanic repair action (KOP-75).
type MechanicAuditEntry struct {
	ID        string
	Domain    string
	Tier      string
	ActionKey string
	Outcome   string // "applied" or "failed"
	Summary   string
	Reversal  string
	ErrorMsg  string
	CreatedAt string
}

// RecordMechanicAudit inserts one mechanic audit row.
func (s *Store) RecordMechanicAudit(ctx context.Context, entry MechanicAuditEntry) error {
	if s == nil {
		return nil
	}
	id := strings.TrimSpace(entry.ID)
	if id == "" {
		id = uuid.NewString()
	}
	_, err := s.ExecContext(ctx,
		`INSERT INTO mechanic_audit (id, domain, tier, action_key, outcome, summary, reversal, error_msg)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id,
		strings.TrimSpace(entry.Domain),
		strings.TrimSpace(entry.Tier),
		strings.TrimSpace(entry.ActionKey),
		strings.TrimSpace(entry.Outcome),
		strings.TrimSpace(entry.Summary),
		strings.TrimSpace(entry.Reversal),
		strings.TrimSpace(entry.ErrorMsg),
	)
	return err
}

// ListMechanicAudit lists recent mechanic audit entries ordered newest-first,
// optionally filtered by domain.
func (s *Store) ListMechanicAudit(ctx context.Context, domain string, limit int) ([]MechanicAuditEntry, error) {
	if s == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	domain = strings.TrimSpace(domain)
	var (
		rows *sql.Rows
		err  error
	)
	if domain != "" {
		rows, err = s.QueryContext(ctx,
			`SELECT id, domain, tier, action_key, outcome, summary, reversal, error_msg, created_at
			   FROM mechanic_audit
			  WHERE domain = ?
			  ORDER BY created_at DESC, rowid DESC
			  LIMIT ?`, domain, limit)
	} else {
		rows, err = s.QueryContext(ctx,
			`SELECT id, domain, tier, action_key, outcome, summary, reversal, error_msg, created_at
			   FROM mechanic_audit
			  ORDER BY created_at DESC, rowid DESC
			  LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []MechanicAuditEntry
	for rows.Next() {
		var e MechanicAuditEntry
		if err := rows.Scan(
			&e.ID, &e.Domain, &e.Tier, &e.ActionKey, &e.Outcome,
			&e.Summary, &e.Reversal, &e.ErrorMsg, &e.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
