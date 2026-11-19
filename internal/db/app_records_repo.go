package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrAppRecordNotFound is returned when an app record does not exist for the given key.
var ErrAppRecordNotFound = errors.New("db: app record not found")

// RedactedBody replaces a record body redacted whole. It is valid JSON, so the body stays
// well-formed under the table's json_valid CHECK.
const RedactedBody = "{}"

// RedactedValue replaces each named field when a record is redacted field by field.
const RedactedValue = "[redacted]"

// AppRecord is one durable record (decision, risk, action) kept by an app, separate from memory.
// Author is the identity that last wrote the row. RedactedAt and RedactedBy are empty until the body
// is redacted.
type AppRecord struct {
	AppID    string
	Kind     string
	RecordID string
	Body     string // JSON
	Status   string
	Author   string
	// ProjectID binds the record to one project (PM-R51). Empty means no project binding,
	// which is what every row written before the binding existed truthfully carries.
	ProjectID  string
	CreatedAt  string
	UpdatedAt  string
	RedactedAt string
	RedactedBy string
}

// AppRecordRepository persists durable app records. Nothing here deletes a row: the only content
// erasure is Redact, which keeps the row and its id (EA-R85).
type AppRecordRepository struct {
	q Querier
}

// NewAppRecordRepository creates an app record repository.
func NewAppRecordRepository(q Querier) *AppRecordRepository {
	return &AppRecordRepository{q: q}
}

const appRecordColumns = `app_id, kind, record_id, body, status, author, project_id, created_at, updated_at,
	COALESCE(redacted_at, ''), COALESCE(redacted_by, '')`

// Create inserts a record. A record with the same (app, kind, id) is a conflict error, never an
// overwrite: a second writer must not silently replace a decision.
func (r *AppRecordRepository) Create(ctx context.Context, rec AppRecord) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO app_records (app_id, kind, record_id, body, status, author, project_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		rec.AppID, rec.Kind, rec.RecordID, rec.Body, rec.Status, rec.Author, rec.ProjectID)
	return err
}

// Update replaces the body and status of an existing record and stamps the updating author and time.
func (r *AppRecordRepository) Update(ctx context.Context, rec AppRecord) error {
	res, err := r.q.ExecContext(ctx,
		`UPDATE app_records SET body = ?, status = ?, author = ?, updated_at = datetime('now')
		 WHERE app_id = ? AND kind = ? AND record_id = ?`,
		rec.Body, rec.Status, rec.Author, rec.AppID, rec.Kind, rec.RecordID)
	return requireOneRow(res, err)
}

// Get returns one record, or ErrAppRecordNotFound.
func (r *AppRecordRepository) Get(ctx context.Context, appID, kind, recordID string) (AppRecord, error) {
	rec, err := scanAppRecord(r.q.QueryRowContext(ctx,
		`SELECT `+appRecordColumns+` FROM app_records WHERE app_id = ? AND kind = ? AND record_id = ?`,
		appID, kind, recordID))
	if errors.Is(err, sql.ErrNoRows) {
		return AppRecord{}, ErrAppRecordNotFound
	}
	return rec, err
}

// ListByKind returns an app's records of one kind, oldest first.
func (r *AppRecordRepository) ListByKind(ctx context.Context, appID, kind string) ([]AppRecord, error) {
	return r.list(ctx, `WHERE app_id = ? AND kind = ?`, appID, kind)
}

// ListByStatus returns an app's records in one status, oldest first.
func (r *AppRecordRepository) ListByStatus(ctx context.Context, appID, status string) ([]AppRecord, error) {
	return r.list(ctx, `WHERE app_id = ? AND status = ?`, appID, status)
}

// Redact erases record content in place and records that it happened. With no fields the whole body
// becomes RedactedBody. With fields, each named field that exists in the body becomes RedactedValue
// and the rest of the body is untouched. The row, its id, kind and status survive in both cases.
// A field name may not contain a double quote: it is spliced into a JSON path.
func (r *AppRecordRepository) Redact(ctx context.Context, appID, kind, recordID, redactedBy string, fields ...string) error {
	body := "?"
	args := []any{}
	if len(fields) == 0 {
		args = append(args, RedactedBody)
	} else {
		body = "json_replace(body" + strings.Repeat(", ?, ?", len(fields)) + ")"
		for _, f := range fields {
			if strings.ContainsRune(f, '"') {
				return fmt.Errorf("db: redact field %q: a double quote is not allowed in a field name", f)
			}
			args = append(args, `$."`+f+`"`, RedactedValue)
		}
	}
	args = append(args, redactedBy, appID, kind, recordID)
	res, err := r.q.ExecContext(ctx,
		`UPDATE app_records SET body = `+body+`, redacted_at = datetime('now'), redacted_by = ?,
		 updated_at = datetime('now') WHERE app_id = ? AND kind = ? AND record_id = ?`, args...)
	return requireOneRow(res, err)
}

func (r *AppRecordRepository) list(ctx context.Context, where string, args ...any) ([]AppRecord, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+appRecordColumns+` FROM app_records `+where+` ORDER BY created_at, record_id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AppRecord
	for rows.Next() {
		rec, err := scanAppRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func scanAppRecord(s interface{ Scan(...any) error }) (AppRecord, error) {
	var rec AppRecord
	err := s.Scan(&rec.AppID, &rec.Kind, &rec.RecordID, &rec.Body, &rec.Status, &rec.Author, &rec.ProjectID,
		&rec.CreatedAt, &rec.UpdatedAt, &rec.RedactedAt, &rec.RedactedBy)
	return rec, err
}

// requireOneRow maps "no row matched" to ErrAppRecordNotFound so a write to a missing key is loud.
func requireOneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrAppRecordNotFound
	}
	return nil
}
