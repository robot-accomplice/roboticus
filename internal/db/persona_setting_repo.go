package db

import (
	"context"
	"database/sql"
)

// PersonaSettingWrite is one persona-declared setting being set. StoredValue is what runtime_settings
// keeps: the plain value, or for a secret only a keystore reference. AuditValue is what the audit
// row keeps: the plain value, or nil for a secret (Redacted = true).
type PersonaSettingWrite struct {
	// Key is the declared key (audit row). RuntimeKey is its runtime_settings key.
	Key         string
	RuntimeKey  string
	StoredValue string
	AuditValue  *string
	Redacted    bool
	Actor       string
	Source      string
}

// WritePersonaSetting upserts the value and inserts its audit row in ONE transaction. If the audit
// insert fails the upsert rolls back, so a value never changes without evidence of the change.
func WritePersonaSetting(ctx context.Context, store *Store, w PersonaSettingWrite) error {
	return store.InTx(ctx, func(tx *sql.Tx) error {
		if err := NewRouteQueries(tx).UpsertRuntimeSetting(ctx, w.RuntimeKey, w.StoredValue); err != nil {
			return err
		}
		redacted := 0
		if w.Redacted {
			redacted = 1
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO setting_audit (id, key, value, value_redacted, actor, source) VALUES (?, ?, ?, ?, ?, ?)`,
			NewID(), w.Key, w.AuditValue, redacted, w.Actor, w.Source)
		return err
	})
}

// PersonaSettingIsSet reports whether runtime_settings holds a non-empty value for key.
func PersonaSettingIsSet(ctx context.Context, q Querier, key string) (bool, error) {
	var v string
	err := NewRouteQueries(q).GetRuntimeSetting(ctx, key).Scan(&v)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return v != "", nil
}
