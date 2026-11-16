package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"kopos/internal/core"
)

// Autonomy modes. The engine stores a mode and never picks one: the operator sets it.
const (
	ModePropose = "propose" // ask first; the default for an action with no row
	ModeShadow  = "shadow"  // record what would be done, do nothing
	ModeAuto    = "auto"    // act without asking
)

// Outcomes an operator can give a proposed or shadowed act.
const (
	OutcomeApproved   = "approved"
	OutcomeRejected   = "rejected"
	OutcomeOverridden = "overridden"
)

// AutonomyChange is one row of the mode change history.
type AutonomyChange struct {
	AppID, Action, OldMode, NewMode, ChangedBy, Reason, CreatedAt string
}

// ShadowEntry is one act an app would have done in shadow mode. Intended is JSON.
type ShadowEntry struct {
	AppID, Action, Intended, CreatedAt string
}

// AppAutonomyRepository stores the autonomy mode per (app, action), its history, the shadow log and
// the outcome counts. It decides nothing and ships no thresholds. Nothing here deletes a row: a
// revocation moves the count epoch forward instead (PM-R32).
type AppAutonomyRepository struct {
	q Querier
}

// NewAppAutonomyRepository creates an app autonomy repository.
func NewAppAutonomyRepository(q Querier) *AppAutonomyRepository {
	return &AppAutonomyRepository{q: q}
}

func validMode(m string) bool {
	return m == ModePropose || m == ModeShadow || m == ModeAuto
}

func validOutcome(o string) bool {
	return o == OutcomeApproved || o == OutcomeRejected || o == OutcomeOverridden
}

// Mode returns the stored mode, or ModePropose when the action has no row. Reading writes nothing,
// so an action the operator never configured always asks first.
func (r *AppAutonomyRepository) Mode(ctx context.Context, appID, action string) (string, error) {
	return readMode(ctx, r.q, appID, action)
}

func readMode(ctx context.Context, q Querier, appID, action string) (string, error) {
	var mode string
	err := q.QueryRowContext(ctx,
		`SELECT mode FROM app_action_autonomy WHERE app_id = ? AND action = ?`, appID, action).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return ModePropose, nil
	}
	return mode, err
}

// write runs fn in one transaction when the repo holds a *Store, so a mode change and its history
// row commit together. When the Querier is already a transaction the caller owns atomicity. Same
// pattern as RBACRepository.rbacWrite.
//
// The write is tagged DBWriterAppAutonomy, a background writer, so these rare operator-driven
// writes yield to the inference and startup paths at the single serialized writer.
func (r *AppAutonomyRepository) write(ctx context.Context, fn func(q Querier) error) error {
	ctx = core.WithDBWriter(ctx, core.DBWriterAppAutonomy)
	if store, ok := r.q.(*Store); ok {
		return store.InTx(ctx, func(tx *sql.Tx) error { return fn(tx) })
	}
	return fn(r.q)
}

// SetMode changes the mode and appends one history row. A change to the same mode still writes the
// row: the operator asserted the mode, and the trail should show it.
func (r *AppAutonomyRepository) SetMode(ctx context.Context, appID, action, newMode, changedBy, reason string) error {
	if !validMode(newMode) {
		return fmt.Errorf("db: unknown autonomy mode %q", newMode)
	}
	if err := requireAuthority(changedBy, reason); err != nil {
		return err
	}
	return r.change(ctx, appID, action, newMode, changedBy, reason, 0)
}

// Revoke returns the action to propose and starts a new count epoch, so the qualifying counts read
// zero again. The superseded outcome rows stay (PM-R32).
func (r *AppAutonomyRepository) Revoke(ctx context.Context, appID, action, changedBy, reason string) error {
	if err := requireAuthority(changedBy, reason); err != nil {
		return err
	}
	return r.change(ctx, appID, action, ModePropose, changedBy, reason, 1)
}

func requireAuthority(changedBy, reason string) error {
	if changedBy == "" {
		return errors.New("db: autonomy change needs changed_by")
	}
	if reason == "" {
		return errors.New("db: autonomy change needs a reason")
	}
	return nil
}

// change upserts the autonomy row, adding epochBump to count_epoch, and appends the history row.
func (r *AppAutonomyRepository) change(ctx context.Context, appID, action, newMode, changedBy, reason string, epochBump int) error {
	return r.write(ctx, func(q Querier) error {
		oldMode, err := readMode(ctx, q, appID, action)
		if err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx,
			`INSERT INTO app_action_autonomy (app_id, action, mode, count_epoch, updated_by)
			 VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT(app_id, action) DO UPDATE SET
			   mode = excluded.mode,
			   count_epoch = count_epoch + ?,
			   updated_at = datetime('now'),
			   updated_by = excluded.updated_by`,
			appID, action, newMode, epochBump, changedBy, epochBump); err != nil {
			return err
		}
		_, err = q.ExecContext(ctx,
			`INSERT INTO app_action_autonomy_history (id, app_id, action, old_mode, new_mode, changed_by, reason)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			NewID(), appID, action, oldMode, newMode, changedBy, reason)
		return err
	})
}

// RecordOutcome stamps an outcome with the action's current count epoch, read in the same statement
// so the stamp cannot race a revocation.
func (r *AppAutonomyRepository) RecordOutcome(ctx context.Context, appID, action, mode, outcome string) error {
	if !validOutcome(outcome) {
		return fmt.Errorf("db: unknown autonomy outcome %q", outcome)
	}
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO app_action_outcomes (id, app_id, action, mode, outcome, epoch)
		 VALUES (?, ?, ?, ?, ?,
		   COALESCE((SELECT count_epoch FROM app_action_autonomy WHERE app_id = ? AND action = ?), 0))`,
		NewID(), appID, action, mode, outcome, appID, action)
	return err
}

// Counts returns outcome counts keyed by mode, then outcome, for the current epoch only.
func (r *AppAutonomyRepository) Counts(ctx context.Context, appID, action string) (map[string]map[string]int, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT mode, outcome, COUNT(*) FROM app_action_outcomes
		 WHERE app_id = ? AND action = ?
		   AND epoch = COALESCE((SELECT count_epoch FROM app_action_autonomy WHERE app_id = ? AND action = ?), 0)
		 GROUP BY mode, outcome`, appID, action, appID, action)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	counts := map[string]map[string]int{}
	for rows.Next() {
		var mode, outcome string
		var n int
		if err := rows.Scan(&mode, &outcome, &n); err != nil {
			return nil, err
		}
		if counts[mode] == nil {
			counts[mode] = map[string]int{}
		}
		counts[mode][outcome] = n
	}
	return counts, rows.Err()
}

// RecordShadow logs what the app would have done. intended is JSON.
func (r *AppAutonomyRepository) RecordShadow(ctx context.Context, appID, action, intended string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO app_action_shadow_log (id, app_id, action, intended) VALUES (?, ?, ?, ?)`,
		NewID(), appID, action, intended)
	return err
}

// History returns the mode changes for an action, oldest first.
func (r *AppAutonomyRepository) History(ctx context.Context, appID, action string) ([]AutonomyChange, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT app_id, action, old_mode, new_mode, changed_by, reason, created_at
		 FROM app_action_autonomy_history WHERE app_id = ? AND action = ?
		 ORDER BY created_at, rowid`, appID, action)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []AutonomyChange
	for rows.Next() {
		var c AutonomyChange
		if err := rows.Scan(&c.AppID, &c.Action, &c.OldMode, &c.NewMode, &c.ChangedBy, &c.Reason, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Shadow returns the shadow log for an action, oldest first.
func (r *AppAutonomyRepository) Shadow(ctx context.Context, appID, action string) ([]ShadowEntry, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT app_id, action, intended, created_at FROM app_action_shadow_log
		 WHERE app_id = ? AND action = ? ORDER BY created_at, rowid`, appID, action)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ShadowEntry
	for rows.Next() {
		var e ShadowEntry
		if err := rows.Scan(&e.AppID, &e.Action, &e.Intended, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
