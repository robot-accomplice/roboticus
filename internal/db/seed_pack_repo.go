package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SeedPackLoan records a pack lent to (or withdrawn from) this instance.
type SeedPackLoan struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	Author      string `json:"author"`
	Trust       string `json:"trust"`
	Description string `json:"description"`
	Status      string `json:"status"`
	LentAt      int64  `json:"lent_at"`
	WithdrawnAt int64  `json:"withdrawn_at,omitempty"`
	UpdatedAt   int64  `json:"updated_at"`
	ActiveCount int    `json:"active_count"`
}

// SeedPackEntry maps one entry of a lent seed pack to the row it wrote in permanent memory.
type SeedPackEntry struct {
	ID          string
	PackID      string
	PackVersion string
	EntryKind   string // "fact" | "lesson" | "procedure"
	EntryKey    string
	TargetTable string // "semantic_memory" | "lesson_memory" | "procedural_memory"
	TargetID    string
	Status      string // "active" | "superseded" | "withdrawn"
	CreatedAt   int64
	UpdatedAt   int64
}

// SeedPackRepository persists seed pack loans, provenance rows, and safe pack-scoped memory writes.
type SeedPackRepository struct {
	store *Store
}

// NewSeedPackRepository creates a repository for seed pack persistence.
func NewSeedPackRepository(store *Store) *SeedPackRepository {
	return &SeedPackRepository{store: store}
}

// ListLoans returns all lent and withdrawn seed packs with their active entry counts.
func (r *SeedPackRepository) ListLoans(ctx context.Context) ([]SeedPackLoan, error) {
	rows, err := r.store.QueryContext(ctx, `
		SELECT l.id, l.version, l.author, l.trust, l.description, l.status,
		       l.lent_at, COALESCE(l.withdrawn_at, 0), l.updated_at,
		       (SELECT COUNT(*) FROM seed_pack_entries e WHERE e.pack_id = l.id AND e.status = 'active')
		  FROM seed_pack_loans l
		 ORDER BY l.updated_at DESC, l.id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SeedPackLoan
	for rows.Next() {
		var l SeedPackLoan
		if err := rows.Scan(&l.ID, &l.Version, &l.Author, &l.Trust, &l.Description,
			&l.Status, &l.LentAt, &l.WithdrawnAt, &l.UpdatedAt, &l.ActiveCount); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetLoan returns a single loan record, or sql.ErrNoRows if never lent.
func (r *SeedPackRepository) GetLoan(ctx context.Context, packID string) (SeedPackLoan, error) {
	var l SeedPackLoan
	err := r.store.QueryRowContext(ctx, `
		SELECT l.id, l.version, l.author, l.trust, l.description, l.status,
		       l.lent_at, COALESCE(l.withdrawn_at, 0), l.updated_at,
		       (SELECT COUNT(*) FROM seed_pack_entries e WHERE e.pack_id = l.id AND e.status = 'active')
		  FROM seed_pack_loans l WHERE l.id = ?`, packID).
		Scan(&l.ID, &l.Version, &l.Author, &l.Trust, &l.Description,
			&l.Status, &l.LentAt, &l.WithdrawnAt, &l.UpdatedAt, &l.ActiveCount)
	return l, err
}

// ListEntries returns all provenance entries for packID.
func (r *SeedPackRepository) ListEntries(ctx context.Context, packID string) ([]SeedPackEntry, error) {
	rows, err := r.store.QueryContext(ctx, `
		SELECT id, pack_id, pack_version, entry_kind, entry_key, target_table, target_id, status, created_at, updated_at
		  FROM seed_pack_entries
		 WHERE pack_id = ?
		 ORDER BY entry_kind, entry_key`, packID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SeedPackEntry
	for rows.Next() {
		var e SeedPackEntry
		if err := rows.Scan(&e.ID, &e.PackID, &e.PackVersion, &e.EntryKind, &e.EntryKey,
			&e.TargetTable, &e.TargetID, &e.Status, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SemanticTargetState reports whether an active semantic_memory row exists for (category, key)
// and whether it is currently owned by packID.
func (r *SeedPackRepository) SemanticTargetState(ctx context.Context, packID, category, key string) (existingID string, ownedByPack bool, err error) {
	err = r.store.QueryRowContext(ctx, `
		SELECT id FROM semantic_memory
		 WHERE category = ? AND key = ? AND memory_state = 'active'
		 ORDER BY updated_at DESC LIMIT 1`, category, key).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var count int
	if err := r.store.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM seed_pack_entries
		 WHERE pack_id = ? AND target_table = 'semantic_memory' AND target_id = ? AND status = 'active'`,
		packID, existingID).Scan(&count); err != nil {
		return existingID, false, err
	}
	return existingID, count > 0, nil
}

// LessonTargetState reports whether an active lesson_memory row exists for the given seed key.
func (r *SeedPackRepository) LessonTargetState(ctx context.Context, packID, entryKey string) (existingID string, ownedByPack bool, err error) {
	msgID := "seed:" + packID + ":" + entryKey
	err = r.store.QueryRowContext(ctx, `
		SELECT id FROM lesson_memory WHERE message_id = ? AND memory_state = 'active'`, msgID).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return existingID, true, nil
}

// ProcedureTargetState reports whether a procedural_memory row exists for name and whether packID owns it.
func (r *SeedPackRepository) ProcedureTargetState(ctx context.Context, packID, name string) (existingID string, ownedByPack bool, err error) {
	err = r.store.QueryRowContext(ctx, `SELECT id FROM procedural_memory WHERE name = ?`, name).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var count int
	if err := r.store.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM seed_pack_entries
		 WHERE pack_id = ? AND target_table = 'procedural_memory' AND target_id = ? AND status = 'active'`,
		packID, existingID).Scan(&count); err != nil {
		return existingID, false, err
	}
	return existingID, count > 0, nil
}

// SeedFactWrite describes a semantic_memory row to create/replace during a seed pack lend.
type SeedFactWrite struct {
	EntryKey    string
	Category    string
	Key         string
	Value       string
	Provenance  string
	SourceLabel string
	PriorID     string // non-empty when replacing an earlier version from the same pack
}

// SeedLessonWrite describes a lesson_memory row to create/update during a seed pack lend.
type SeedLessonWrite struct {
	EntryKey  string
	Situation string
	Mistake   string
	Lesson    string
	Quote     string
	Class     string
}

// SeedProcedureWrite describes a procedural_memory row to create/update during a seed pack lend.
type SeedProcedureWrite struct {
	EntryKey   string
	Name       string
	Steps      string
	Provenance string
}

// CommitLend writes the loan record, all planned memory rows, and their provenance entries in one transaction.
func (r *SeedPackRepository) CommitLend(
	ctx context.Context,
	loan SeedPackLoan,
	facts []SeedFactWrite,
	lessons []SeedLessonWrite,
	procedures []SeedProcedureWrite,
) error {
	nowMs := time.Now().UnixMilli()
	nowISO := time.Now().UTC().Format("2006-01-02 15:04:05")
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		if err := upsertSeedPackLoan(ctx, tx, loan, nowMs); err != nil {
			return err
		}
		for _, f := range facts {
			if err := lendSeedFact(ctx, tx, loan, f, nowMs); err != nil {
				return err
			}
		}
		for _, l := range lessons {
			if err := lendSeedLesson(ctx, tx, loan, l, nowISO, nowMs); err != nil {
				return err
			}
		}
		for _, p := range procedures {
			if err := lendSeedProcedure(ctx, tx, loan, p, nowMs); err != nil {
				return err
			}
		}
		return nil
	})
}

func upsertSeedPackLoan(ctx context.Context, tx *sql.Tx, loan SeedPackLoan, nowMs int64) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO seed_pack_loans (id, version, author, trust, description, status, lent_at, withdrawn_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'active', ?, NULL, ?)
		ON CONFLICT(id) DO UPDATE SET
			version = excluded.version,
			author = excluded.author,
			trust = excluded.trust,
			description = excluded.description,
			status = 'active',
			withdrawn_at = NULL,
			updated_at = excluded.updated_at`,
		loan.ID, loan.Version, loan.Author, loan.Trust, loan.Description, nowMs, nowMs)
	return err
}

func upsertSeedPackEntry(ctx context.Context, tx *sql.Tx, loan SeedPackLoan, kind, key, table, targetID string, nowMs int64) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO seed_pack_entries (id, pack_id, pack_version, entry_kind, entry_key, target_table, target_id, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)
		ON CONFLICT(pack_id, entry_kind, entry_key) DO UPDATE SET
			pack_version = excluded.pack_version,
			target_table = excluded.target_table,
			target_id = excluded.target_id,
			status = 'active',
			updated_at = excluded.updated_at`,
		NewID(), loan.ID, loan.Version, kind, key, table, targetID, nowMs, nowMs)
	return err
}

func lendSeedFact(ctx context.Context, tx *sql.Tx, loan SeedPackLoan, f SeedFactWrite, nowMs int64) error {
	newID := NewID()
	if f.PriorID != "" {
		// Park the superseded pack row under a suffixed key so the active row keeps the
		// canonical (category, key) slot while preserving the full supersession chain.
		if _, err := tx.ExecContext(ctx, `
			UPDATE semantic_memory
			   SET key = key || '@superseded-' || id,
			       memory_state = 'stale',
			       state_reason = 'superseded by newer seed pack version',
			       superseded_by = ?
			 WHERE id = ?`, newID, f.PriorID); err != nil {
			return err
		}
	} else {
		// Clear any inactive/withdrawn historical row holding the (category, key) UNIQUE slot.
		if _, err := tx.ExecContext(ctx, `
			UPDATE semantic_memory
			   SET key = key || '@retired-' || id
			 WHERE category = ? AND key = ? AND memory_state != 'active'`,
			f.Category, f.Key); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO semantic_memory (id, category, key, value, confidence, provenance, source_label, memory_state)
		VALUES (?, ?, ?, ?, 0.85, ?, ?, 'active')`,
		newID, f.Category, f.Key, f.Value, f.Provenance, f.SourceLabel); err != nil {
		return err
	}
	return upsertSeedPackEntry(ctx, tx, loan, "fact", f.EntryKey, tableSemanticMemory, newID, nowMs)
}

func lendSeedLesson(ctx context.Context, tx *sql.Tx, loan SeedPackLoan, l SeedLessonWrite, nowISO string, nowMs int64) error {
	msgID := "seed:" + loan.ID + ":" + l.EntryKey
	sessID := "seed:" + loan.ID
	var targetID string
	err := tx.QueryRowContext(ctx, `SELECT id FROM lesson_memory WHERE message_id = ?`, msgID).Scan(&targetID)
	if errors.Is(err, sql.ErrNoRows) {
		targetID = NewID()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO lesson_memory (id, group_id, message_id, session_id, corrected_at, quote, mistake, situation, lesson, class, memory_state)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active')`,
			targetID, targetID, msgID, sessID, nowISO, l.Quote, l.Mistake, l.Situation, l.Lesson, l.Class); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE lesson_memory
			   SET corrected_at = ?, quote = ?, mistake = ?, situation = ?, lesson = ?, class = ?, memory_state = 'active'
			 WHERE id = ?`,
			nowISO, l.Quote, l.Mistake, l.Situation, l.Lesson, l.Class, targetID); err != nil {
			return err
		}
	}
	return upsertSeedPackEntry(ctx, tx, loan, "lesson", l.EntryKey, "lesson_memory", targetID, nowMs)
}

func lendSeedProcedure(ctx context.Context, tx *sql.Tx, loan SeedPackLoan, p SeedProcedureWrite, nowMs int64) error {
	var targetID string
	err := tx.QueryRowContext(ctx, `SELECT id FROM procedural_memory WHERE name = ?`, p.Name).Scan(&targetID)
	if errors.Is(err, sql.ErrNoRows) {
		targetID = NewID()
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO procedural_memory (id, name, steps, provenance)
			VALUES (?, ?, ?, ?)`, targetID, p.Name, p.Steps, p.Provenance); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		if _, err := tx.ExecContext(ctx, `
			UPDATE procedural_memory
			   SET steps = ?, provenance = ?, updated_at = datetime('now')
			 WHERE id = ?`, p.Steps, p.Provenance, targetID); err != nil {
			return err
		}
	}
	return upsertSeedPackEntry(ctx, tx, loan, "procedure", p.EntryKey, tableProceduralMemory, targetID, nowMs)
}

// SeedWithdrawResult summarizes what a pack withdrawal retired vs preserved.
type SeedWithdrawResult struct {
	PackID    string
	Withdrawn int
	Preserved int // rows already superseded by locally learned knowledge
}

// WithdrawPack retires every active pack-owned row that has not been superseded by locally
// learned knowledge, and marks the loan withdrawn while keeping the audit record.
func (r *SeedPackRepository) WithdrawPack(ctx context.Context, packID string) (SeedWithdrawResult, error) {
	res := SeedWithdrawResult{PackID: packID}
	entries, err := r.ListEntries(ctx, packID)
	if err != nil {
		return res, err
	}
	nowMs := time.Now().UnixMilli()
	err = r.store.InTx(ctx, func(tx *sql.Tx) error {
		for _, e := range entries {
			if e.Status != "active" {
				continue
			}
			preserved, werr := withdrawSeedPackEntry(ctx, tx, e, nowMs)
			if werr != nil {
				return werr
			}
			if preserved {
				res.Preserved++
			} else {
				res.Withdrawn++
			}
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE seed_pack_loans
			   SET status = 'withdrawn', withdrawn_at = ?, updated_at = ?
			 WHERE id = ?`, nowMs, nowMs, packID)
		return err
	})
	return res, err
}

func withdrawSeedPackEntry(ctx context.Context, tx *sql.Tx, e SeedPackEntry, nowMs int64) (bool, error) {
	var preserved bool
	var err error
	switch e.TargetTable {
	case tableSemanticMemory:
		preserved, err = withdrawSemanticEntry(ctx, tx, e, nowMs)
	case "lesson_memory":
		preserved, err = withdrawLessonEntry(ctx, tx, e, nowMs)
	case tableProceduralMemory:
		_, err = tx.ExecContext(ctx, `DELETE FROM procedural_memory WHERE id = ?`, e.TargetID)
	}
	if err != nil || preserved {
		return preserved, err
	}
	_, err = tx.ExecContext(ctx,
		`UPDATE seed_pack_entries SET status = 'withdrawn', updated_at = ? WHERE id = ?`, nowMs, e.ID)
	return false, err
}

func withdrawSemanticEntry(ctx context.Context, tx *sql.Tx, e SeedPackEntry, nowMs int64) (bool, error) {
	var state string
	var supersededBy sql.NullString
	qerr := tx.QueryRowContext(ctx,
		`SELECT memory_state, superseded_by FROM semantic_memory WHERE id = ?`, e.TargetID).
		Scan(&state, &supersededBy)
	if errors.Is(qerr, sql.ErrNoRows) || state != "active" || (supersededBy.Valid && supersededBy.String != "") {
		// Already superseded or retired locally: preserve local history, mark entry superseded.
		_, uerr := tx.ExecContext(ctx,
			`UPDATE seed_pack_entries SET status = 'superseded', updated_at = ? WHERE id = ?`, nowMs, e.ID)
		return true, uerr
	}
	if qerr != nil {
		return false, qerr
	}
	_, uerr := tx.ExecContext(ctx, `
		UPDATE semantic_memory
		   SET memory_state = 'stale',
		       state_reason = 'seed pack withdrawn'
		 WHERE id = ?`, e.TargetID)
	return false, uerr
}

func withdrawLessonEntry(ctx context.Context, tx *sql.Tx, e SeedPackEntry, nowMs int64) (bool, error) {
	var state string
	qerr := tx.QueryRowContext(ctx,
		`SELECT memory_state FROM lesson_memory WHERE id = ?`, e.TargetID).Scan(&state)
	if errors.Is(qerr, sql.ErrNoRows) || state != "active" {
		_, uerr := tx.ExecContext(ctx,
			`UPDATE seed_pack_entries SET status = 'superseded', updated_at = ? WHERE id = ?`, nowMs, e.ID)
		return true, uerr
	}
	if qerr != nil {
		return false, qerr
	}
	_, uerr := tx.ExecContext(ctx,
		`UPDATE lesson_memory SET memory_state = 'stale' WHERE id = ?`, e.TargetID)
	return false, uerr
}

// NamedProcedureSteps is one active procedural_memory row with explicit steps.
type NamedProcedureSteps struct {
	Name  string
	Steps string
}

// FindNamedProcedureSteps returns active procedural_memory rows whose name or steps match
// the supplied SQL LIKE predicate (with optional scope filter).
func (r *SeedPackRepository) FindNamedProcedureSteps(ctx context.Context, matchSQL string, matchArgs []any, scopeSQL string, scopeArgs []any, limit int) ([]NamedProcedureSteps, error) {
	if r.store == nil || matchSQL == "" || limit <= 0 {
		return nil, nil
	}
	args := make([]any, 0, len(matchArgs)+len(scopeArgs)+1)
	args = append(args, matchArgs...)
	args = append(args, scopeArgs...)
	args = append(args, limit)
	rows, err := r.store.QueryContext(ctx,
		`SELECT name, steps FROM procedural_memory
		  WHERE memory_state = 'active'
		    AND TRIM(COALESCE(steps, '')) != ''
		    AND (category IS NULL OR category != 'workflow')
		    AND `+matchSQL+scopeSQL+`
		  ORDER BY updated_at DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []NamedProcedureSteps
	for rows.Next() {
		var p NamedProcedureSteps
		if rows.Scan(&p.Name, &p.Steps) != nil {
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
