package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	MechanicQuarantineStatusRestored          = "restored"
	MechanicQuarantineStatusNeedsManualAction = "needs_manual_action"
	MechanicQuarantineStatusExpired           = "expired"

	mechanicQuarantineTimestampFormat = time.RFC3339
)

// mechanicQuarantineTables is the allowlist of tables the mechanic may quarantine
// rows from, mapping each to its primary-key column. Most rows are keyed by "id";
// the identity table is a key/value store keyed by "key". The key column is used
// for the row-snapshot lookup and the restore existence check; the row payload
// itself carries every column, so restore re-inserts the full row regardless.
var mechanicQuarantineTables = map[string]string{
	tableEpisodicMemory: "id",
	tableSemanticMemory: "id",
	tableKnowledgeFacts: "id",
	"memory_index":    "id",
	"identity":        "key",
}

type MechanicQuarantineOptions struct {
	SourceTable   string
	SourceIDs     []string
	Reason        string
	Diagnosis     string
	RepairRunID   string
	RetentionDays int
}

type MechanicQuarantineRecord struct {
	ID             string         `json:"id"`
	RemovedAt      string         `json:"removed_at"`
	ExpiresAt      string         `json:"expires_at"`
	SourceTable    string         `json:"source_table"`
	SourceID       string         `json:"source_id"`
	Reason         string         `json:"reason"`
	Diagnosis      string         `json:"diagnosis"`
	RepairRunID    string         `json:"repair_run_id"`
	RowPayloadJSON string         `json:"row_payload_json"`
	RowHash        string         `json:"row_hash"`
	RestoredAt     sql.NullString `json:"-"`
	RestoreResult  sql.NullString `json:"-"`
}

func (s *Store) QuarantineRows(ctx context.Context, opts MechanicQuarantineOptions) ([]MechanicQuarantineRecord, error) {
	table, keyColumn, err := normalizeMechanicQuarantineTable(opts.SourceTable)
	if err != nil {
		return nil, err
	}
	if len(opts.SourceIDs) == 0 {
		return nil, nil
	}
	reason := strings.TrimSpace(opts.Reason)
	if reason == "" {
		return nil, fmt.Errorf("mechanic quarantine reason is required")
	}
	diagnosis := strings.TrimSpace(opts.Diagnosis)
	if diagnosis == "" {
		return nil, fmt.Errorf("mechanic quarantine diagnosis is required")
	}
	if opts.RetentionDays < 1 {
		return nil, fmt.Errorf("mechanic quarantine retention days must be > 0")
	}

	expiresAt := time.Now().UTC().AddDate(0, 0, opts.RetentionDays).Format(mechanicQuarantineTimestampFormat)
	records := make([]MechanicQuarantineRecord, 0, len(opts.SourceIDs))
	tx, finish, err := s.beginWriteTx(ctx)
	if err != nil {
		return nil, err
	}
	defer finish()
	defer func() { _ = tx.Rollback() }()

	for _, sourceID := range uniqueNonEmptyStrings(opts.SourceIDs) {
		payload, err := scanTableRowPayload(ctx, tx, table, keyColumn, sourceID)
		if err != nil {
			return nil, err
		}
		if payload == "" {
			continue
		}
		sum := sha256.Sum256([]byte(payload))
		record := MechanicQuarantineRecord{
			ID:             NewID(),
			ExpiresAt:      expiresAt,
			SourceTable:    table,
			SourceID:       sourceID,
			Reason:         reason,
			Diagnosis:      diagnosis,
			RepairRunID:    strings.TrimSpace(opts.RepairRunID),
			RowPayloadJSON: payload,
			RowHash:        hex.EncodeToString(sum[:]),
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO mechanic_quarantine
			  (id, expires_at, source_table, source_id, reason, diagnosis, repair_run_id, row_payload_json, row_hash)
			  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			record.ID, record.ExpiresAt, record.SourceTable, record.SourceID, record.Reason,
			record.Diagnosis, record.RepairRunID, record.RowPayloadJSON, record.RowHash,
		); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return records, nil
}

func (s *Store) RestoreQuarantinedRow(ctx context.Context, quarantineID string) (string, error) {
	record, err := s.GetMechanicQuarantineRecord(ctx, quarantineID)
	if err != nil {
		return "", err
	}
	table, keyColumn, err := normalizeMechanicQuarantineTable(record.SourceTable)
	if err != nil {
		return "", err
	}
	var existing int
	if err := s.writeDB.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE %s = ?`, table, keyColumn), record.SourceID).Scan(&existing); err != nil {
		return "", err
	}
	if existing > 0 {
		result := MechanicQuarantineStatusNeedsManualAction + ": target row already exists"
		return result, s.markQuarantineRestoreResult(ctx, record.ID, result)
	}

	currentColumns, err := tableColumns(ctx, s.readDB, table)
	if err != nil {
		return "", err
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(record.RowPayloadJSON), &payload); err != nil {
		return "", err
	}
	columns := make([]string, 0, len(payload))
	args := make([]any, 0, len(payload))
	for column, value := range payload {
		if _, ok := currentColumns[column]; !ok {
			result := MechanicQuarantineStatusNeedsManualAction + ": schema mismatch"
			return result, s.markQuarantineRestoreResult(ctx, record.ID, result)
		}
		columns = append(columns, column)
		args = append(args, value)
	}
	slices.Sort(columns)
	args = args[:0]
	for _, column := range columns {
		args = append(args, payload[column])
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(columns)), ",")
	query := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, table, strings.Join(columns, ","), placeholders)
	if _, err := s.writeDB.ExecContext(ctx, query, args...); err != nil {
		return "", err
	}
	return MechanicQuarantineStatusRestored, s.markQuarantineRestoreResult(ctx, record.ID, MechanicQuarantineStatusRestored)
}

func (s *Store) GetMechanicQuarantineRecord(ctx context.Context, id string) (MechanicQuarantineRecord, error) {
	var record MechanicQuarantineRecord
	err := s.writeDB.QueryRowContext(ctx,
		`SELECT id, removed_at, expires_at, source_table, COALESCE(source_id, ''),
		        reason, diagnosis, COALESCE(repair_run_id, ''), row_payload_json, row_hash,
		        restored_at, restore_result
		   FROM mechanic_quarantine
		  WHERE id = ?`,
		id,
	).Scan(
		&record.ID, &record.RemovedAt, &record.ExpiresAt, &record.SourceTable, &record.SourceID,
		&record.Reason, &record.Diagnosis, &record.RepairRunID, &record.RowPayloadJSON, &record.RowHash,
		&record.RestoredAt, &record.RestoreResult,
	)
	return record, err
}

func (s *Store) ListMechanicQuarantine(ctx context.Context) ([]MechanicQuarantineRecord, error) {
	rows, err := s.writeDB.QueryContext(ctx,
		`SELECT id, removed_at, expires_at, source_table, COALESCE(source_id, ''),
		        reason, diagnosis, COALESCE(repair_run_id, ''), row_payload_json, row_hash,
		        restored_at, restore_result
		   FROM mechanic_quarantine
		  ORDER BY removed_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var records []MechanicQuarantineRecord
	for rows.Next() {
		var record MechanicQuarantineRecord
		if err := rows.Scan(
			&record.ID, &record.RemovedAt, &record.ExpiresAt, &record.SourceTable, &record.SourceID,
			&record.Reason, &record.Diagnosis, &record.RepairRunID, &record.RowPayloadJSON, &record.RowHash,
			&record.RestoredAt, &record.RestoreResult,
		); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

func (s *Store) PurgeExpiredMechanicQuarantine(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.writeDB.ExecContext(ctx,
		`DELETE FROM mechanic_quarantine
		  WHERE restored_at IS NULL
		    AND expires_at <= ?`,
		now.UTC().Format(mechanicQuarantineTimestampFormat),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) markQuarantineRestoreResult(ctx context.Context, id, result string) error {
	if result != MechanicQuarantineStatusRestored {
		_, err := s.writeDB.ExecContext(ctx,
			`UPDATE mechanic_quarantine
			    SET restore_result = ?
			  WHERE id = ?`,
			result, id,
		)
		return err
	}
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE mechanic_quarantine
		    SET restored_at = datetime('now'),
		        restore_result = ?
		  WHERE id = ?`,
		result, id,
	)
	return err
}

// normalizeMechanicQuarantineTable validates the table against the allowlist and
// returns the canonical table name plus its primary-key column.
func normalizeMechanicQuarantineTable(table string) (string, string, error) {
	table = strings.TrimSpace(table)
	keyColumn, ok := mechanicQuarantineTables[table]
	if !ok {
		return "", "", fmt.Errorf("mechanic quarantine table %q is not allowlisted", table)
	}
	return table, keyColumn, nil
}

func scanTableRowPayload(ctx context.Context, tx *sql.Tx, table, keyColumn, id string) (string, error) {
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`SELECT * FROM %s WHERE %s = ?`, table, keyColumn), id)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return "", nil
	}
	columns, err := rows.Columns()
	if err != nil {
		return "", err
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for i := range values {
		pointers[i] = &values[i]
	}
	if err := rows.Scan(pointers...); err != nil {
		return "", err
	}
	payload := make(map[string]any, len(columns))
	for i, column := range columns {
		payload[column] = normalizeSQLiteValue(values[i])
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func normalizeSQLiteValue(value any) any {
	switch v := value.(type) {
	case []byte:
		return string(v)
	default:
		return v
	}
}

func tableColumns(ctx context.Context, db queryer, table string) (map[string]struct{}, error) {
	rows, err := db.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns := map[string]struct{}{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &name, &typ, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		columns[name] = struct{}{}
	}
	return columns, rows.Err()
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func uniqueNonEmptyStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
