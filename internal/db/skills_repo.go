package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// SkillRow represents a row in the skills table.
type SkillRow struct {
	ID                  string
	Name                string
	Kind                string // "structured", "instruction", "scripted", "builtin"
	Description         string
	SourcePath          string
	ContentHash         string
	TriggersJSON        string
	ToolChainJSON       string
	PolicyOverridesJSON string
	ScriptPath          string
	RiskLevel           string
	Enabled             bool
	LastLoadedAt        string
	CreatedAt           string
	Version             string
	Author              string
	RegistrySource      string
	CLIAllowlistJSON    string // JSON array of bare CLI binary names this skill may run (F19)
}

// DiscoveredSkillRow represents a file-backed runtime skill discovered during
// inventory reconciliation. Discovery refreshes metadata but preserves any
// existing operator enable/disable decision.
type DiscoveredSkillRow struct {
	Name             string
	Kind             string
	Description      string
	SourcePath       string
	ContentHash      string
	TriggersJSON     string
	ToolChainJSON    string
	Version          string
	Author           string
	RegistrySource   string
	CLIAllowlistJSON string // JSON array of bare CLI binary names this skill may run (F19)
}

// SkillsRepository handles skill persistence.
type SkillsRepository struct {
	q Querier
}

// NewSkillsRepository creates a skills repository.
func NewSkillsRepository(q Querier) *SkillsRepository {
	return &SkillsRepository{q: q}
}

// Upsert inserts or replaces a skill record. When an existing skill's content
// hash changes, any active CLI grants for that skill are revoked with an audit
// trail event so a modified body cannot reuse an earlier approval (KOP-412).
func (r *SkillsRepository) Upsert(ctx context.Context, row SkillRow) error {
	grants := NewSkillCLIGrantRepository(r.q)
	oldHash, existed := grants.currentSkillHash(ctx, row.Name)

	_, err := r.q.ExecContext(ctx,
		`INSERT INTO skills
		 (id, name, kind, description, source_path, content_hash, triggers_json, tool_chain_json,
		  policy_overrides_json, script_path, risk_level, enabled, last_loaded_at, version, author, registry_source,
		  cli_allowlist_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET
		   kind = excluded.kind,
		   description = excluded.description,
		   source_path = excluded.source_path,
		   content_hash = excluded.content_hash,
		   triggers_json = excluded.triggers_json,
		   tool_chain_json = excluded.tool_chain_json,
		   policy_overrides_json = excluded.policy_overrides_json,
		   script_path = excluded.script_path,
		   risk_level = excluded.risk_level,
		   enabled = excluded.enabled,
		   last_loaded_at = excluded.last_loaded_at,
		   version = excluded.version,
		   author = excluded.author,
		   registry_source = excluded.registry_source,
		   cli_allowlist_json = excluded.cli_allowlist_json`,
		row.ID, row.Name, row.Kind, nullIfEmpty(row.Description), row.SourcePath, row.ContentHash,
		nullIfEmpty(row.TriggersJSON), nullIfEmpty(row.ToolChainJSON), nullIfEmpty(row.PolicyOverridesJSON),
		nullIfEmpty(row.ScriptPath), row.RiskLevel, boolToInt(row.Enabled),
		nullIfEmpty(row.LastLoadedAt), row.Version, row.Author, row.RegistrySource,
		nullIfEmpty(row.CLIAllowlistJSON))
	if err != nil {
		return err
	}
	return r.reconcileGrantsAfterUpsert(ctx, grants, row.Name, oldHash, row.ContentHash, existed)
}

// UpsertDiscovered inserts a newly discovered file-backed skill as enabled, or
// refreshes metadata for an existing row without changing its enabled state.
func (r *SkillsRepository) UpsertDiscovered(ctx context.Context, row DiscoveredSkillRow) error {
	grants := NewSkillCLIGrantRepository(r.q)
	oldHash, existed := grants.currentSkillHash(ctx, row.Name)

	_, err := r.q.ExecContext(ctx,
		`INSERT INTO skills
		 (id, name, kind, description, source_path, content_hash, triggers_json, tool_chain_json,
		  risk_level, enabled, last_loaded_at, version, author, registry_source, cli_allowlist_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'Caution', 1, datetime('now'), ?, ?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET
		   kind = excluded.kind,
		   description = excluded.description,
		   source_path = excluded.source_path,
		   content_hash = excluded.content_hash,
		   triggers_json = excluded.triggers_json,
		   tool_chain_json = excluded.tool_chain_json,
		   last_loaded_at = datetime('now'),
		   version = excluded.version,
		   author = excluded.author,
		   registry_source = excluded.registry_source,
		   cli_allowlist_json = excluded.cli_allowlist_json`,
		NewID(), row.Name, row.Kind, nullIfEmpty(row.Description), row.SourcePath, row.ContentHash,
		nullIfEmpty(row.TriggersJSON), nullIfEmpty(row.ToolChainJSON),
		stringOr(row.Version, "0.0.0"), stringOr(row.Author, "local"), stringOr(row.RegistrySource, "local"),
		nullIfEmpty(row.CLIAllowlistJSON))
	if err != nil {
		return err
	}
	return r.reconcileGrantsAfterUpsert(ctx, grants, row.Name, oldHash, row.ContentHash, existed)
}

func (r *SkillsRepository) reconcileGrantsAfterUpsert(ctx context.Context, grants *SkillCLIGrantRepository, name, oldHash, newHash string, existed bool) error {
	if existed && oldHash != newHash {
		return grants.revokeIfPresent(ctx, name, "system", "skill content changed")
	}
	if !existed && newHash != "" {
		return grants.bindUnboundGrants(ctx, name, newHash)
	}
	return nil
}

// TouchSkillUsage records that a skill actually executed on the live path.
func (r *SkillsRepository) TouchSkillUsage(ctx context.Context, name string) error {
	res, err := r.q.ExecContext(ctx,
		`UPDATE skills
		    SET usage_count = usage_count + 1,
		        last_used_at = datetime('now')
		  WHERE name = ?`,
		name)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNoRowsAffected
	}
	return nil
}

// GetByName retrieves a skill by name. Returns nil if not found.
func (r *SkillsRepository) GetByName(ctx context.Context, name string) (*SkillRow, error) {
	row := r.q.QueryRowContext(ctx,
		`SELECT id, name, kind, COALESCE(description,''), source_path, content_hash,
		        COALESCE(triggers_json,''), COALESCE(tool_chain_json,''), COALESCE(policy_overrides_json,''),
		        COALESCE(script_path,''), risk_level, enabled, COALESCE(last_loaded_at,''), created_at,
		        version, author, registry_source, COALESCE(cli_allowlist_json,'')
		 FROM skills WHERE name = ?`, name)
	var s SkillRow
	var enabled int
	err := row.Scan(&s.ID, &s.Name, &s.Kind, &s.Description, &s.SourcePath, &s.ContentHash,
		&s.TriggersJSON, &s.ToolChainJSON, &s.PolicyOverridesJSON, &s.ScriptPath,
		&s.RiskLevel, &enabled, &s.LastLoadedAt, &s.CreatedAt, &s.Version, &s.Author, &s.RegistrySource,
		&s.CLIAllowlistJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.Enabled = enabled == 1
	return &s, nil
}

// List returns all skills, optionally filtered by kind (empty = all).
func (r *SkillsRepository) List(ctx context.Context, kind string) ([]SkillRow, error) {
	query := `SELECT id, name, kind, COALESCE(description,''), source_path, content_hash,
		         COALESCE(triggers_json,''), COALESCE(tool_chain_json,''), COALESCE(policy_overrides_json,''),
		         COALESCE(script_path,''), risk_level, enabled, COALESCE(last_loaded_at,''), created_at,
		         version, author, registry_source, COALESCE(cli_allowlist_json,'')
		  FROM skills`
	var args []any
	if kind != "" {
		query += " WHERE kind = ?"
		args = append(args, kind)
	}
	query += " ORDER BY name ASC"

	rows, err := r.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []SkillRow
	for rows.Next() {
		var s SkillRow
		var enabled int
		if err := rows.Scan(&s.ID, &s.Name, &s.Kind, &s.Description, &s.SourcePath, &s.ContentHash,
			&s.TriggersJSON, &s.ToolChainJSON, &s.PolicyOverridesJSON, &s.ScriptPath,
			&s.RiskLevel, &enabled, &s.LastLoadedAt, &s.CreatedAt, &s.Version, &s.Author, &s.RegistrySource,
			&s.CLIAllowlistJSON); err != nil {
			return nil, err
		}
		s.Enabled = enabled == 1
		result = append(result, s)
	}
	return result, rows.Err()
}

// EnabledCLIAllowlist returns the bare CLI binary names the scoped_cli runner
// may execute: for every ENABLED skill, the binaries it declares AND the
// operator currently grants it (KOP-346).
//
// The declaration alone is not authority. The skill state sync and the daemon
// inventory both copy a manifest's cli_allowlist into the column without going
// through SkillCompositionRepository.Upsert, so the column records what a file
// on disk asks for, not what an operator allowed. Reading the grant here, at the
// point the binary is authorized, is what makes a revocation take effect at
// once: there is no second place to remember to clear.
//
// Bare names are trimmed and de-duplicated; malformed JSON in a single row is
// skipped (fail-closed for that row) rather than aborting the query.
func (r *SkillsRepository) EnabledCLIAllowlist(ctx context.Context) (map[string]struct{}, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT name, COALESCE(cli_allowlist_json,'') FROM skills
		 WHERE enabled = 1 AND cli_allowlist_json IS NOT NULL AND cli_allowlist_json != ''`)
	if err != nil {
		return nil, err
	}

	// Collect every declaration before asking about grants. SQLite serves one
	// statement at a time per connection, so a grant query inside this loop could
	// block on the cursor still being open.
	declared := make(map[string][]string)
	for rows.Next() {
		var name, raw string
		if err := rows.Scan(&name, &raw); err != nil {
			_ = rows.Close()
			return nil, err
		}
		var names []string
		if err := json.Unmarshal([]byte(raw), &names); err != nil {
			// A single malformed row grants nothing; never widen the allowlist on
			// bad data. Skip it rather than failing the whole gate closed-then-open.
			continue
		}
		declared[name] = append(declared[name], names...)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	grants := NewSkillCLIGrantRepository(r.q)
	allow := make(map[string]struct{})
	for name, names := range declared {
		granted, err := grants.GrantedBinaries(ctx, name)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			// Defense-in-depth: only bare executable names enter the allowlist, so
			// a manifest declaring a path/whitespace entry ("/tmp/evil", "cargo
			// build") is silently dropped here too - not just rejected at exec - and
			// can't become a live grant if the pre-exec check is ever relaxed.
			if n = strings.TrimSpace(n); core.IsBareBinaryName(n) && granted[n] {
				allow[n] = struct{}{}
			}
		}
	}
	return allow, nil
}

// SetEnabled toggles a skill's enabled state.
func (r *SkillsRepository) SetEnabled(ctx context.Context, name string, enabled bool) error {
	res, err := r.q.ExecContext(ctx,
		`UPDATE skills SET enabled = ? WHERE name = ?`, boolToInt(enabled), name)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNoRowsAffected
	}
	return nil
}

// DeleteByID removes a skill by ID and revokes any active CLI grants for its
// name so a later skill with the same name cannot inherit them (KOP-412).
// Returns the number of rows affected.
func (r *SkillsRepository) DeleteByID(ctx context.Context, id string) (int64, error) {
	var name string
	_ = r.q.QueryRowContext(ctx, `SELECT name FROM skills WHERE id = ?`, id).Scan(&name)
	res, err := r.q.ExecContext(ctx, `DELETE FROM skills WHERE id = ?`, id)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return n, err
	}
	if name != "" {
		if rerr := NewSkillCLIGrantRepository(r.q).revokeIfPresent(ctx, name, "system", "skill deleted"); rerr != nil {
			return n, rerr
		}
	}
	return n, nil
}

// ToggleByID flips a skill's enabled flag by ID. Returns rows affected.
func (r *SkillsRepository) ToggleByID(ctx context.Context, id string) (int64, error) {
	res, err := r.q.ExecContext(ctx,
		`UPDATE skills SET enabled = CASE WHEN enabled = 1 THEN 0 ELSE 1 END WHERE id = ?`, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// UpdateField updates a single field on a skill by ID.
func (r *SkillsRepository) UpdateField(ctx context.Context, id, field, value string) error {
	// Only allow known fields to prevent SQL injection.
	allowed := map[string]bool{"description": true, "risk_level": true, "version": true, "enabled": true}
	if !allowed[field] {
		return fmt.Errorf("unknown skill field: %s", field)
	}
	_, err := r.q.ExecContext(ctx,
		`UPDATE skills SET `+field+` = ? WHERE id = ?`, value, id)
	return err
}

// UpdateContentHashByID records the current file content hash for a skill.
func (r *SkillsRepository) UpdateContentHashByID(ctx context.Context, id, hash string) error {
	res, err := r.q.ExecContext(ctx,
		`UPDATE skills SET content_hash = ?, last_loaded_at = datetime('now') WHERE id = ?`, hash, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNoRowsAffected
	}
	return nil
}

func stringOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
