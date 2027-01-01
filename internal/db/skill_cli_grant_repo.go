// Code organization: the operator grant surface for a skill cli_allowlist (KOP-346). It lives apart
// from skill_composition_repo.go because the grant is an authority record, not part of composing a
// skill, and that file is already near the file size limit.
package db

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
)

// Decisions recorded in skill_cli_grant_events.decision. Centralized so the read side and the write
// side cannot drift.
const (
	// SkillCLIGrantGranted records that an operator allowed a set of binaries for one skill.
	SkillCLIGrantGranted = "granted"
	// SkillCLIGrantRevoked withdraws every binary granted to one skill before it.
	SkillCLIGrantRevoked = "revoked"
	// SkillCLIGrantRefused records a write the repository turned away, with what it asked for.
	SkillCLIGrantRefused = "refused"
)

// SkillCLIGrantEvent is one row of the grant trail.
type SkillCLIGrantEvent struct {
	ID        string   `json:"id"`
	Skill     string   `json:"skill"`
	Binaries  []string `json:"binaries"`
	Decision  string   `json:"decision"`
	Actor     string   `json:"actor,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	CreatedAt string   `json:"created_at"`
}

// SkillCLIGrantRepository reads and writes the operator grants for a skill cli_allowlist.
//
// Two tables, because they are two different facts with two different lifetimes:
//
//   - skill_cli_grants is the grant of record: what is allowed right now, one row per
//     skill+binary. It is the ONLY thing read when a binary is authorized, so no second reader
//     can disagree about current state. It is bounded by skill count, so no clock prunes it: an
//     expiring grant would disarm a working skill with no operator deciding anything.
//   - skill_cli_grant_events is the trail: who decided what, when, and why, including refusals.
//     It only ever grows, so the operator owns its window like any other audit record.
//
// Both are written in the same call, and the trail never answers "what is allowed", so the split
// adds no second authority over the live fact.
type SkillCLIGrantRepository struct {
	q Querier
}

func NewSkillCLIGrantRepository(q Querier) *SkillCLIGrantRepository {
	return &SkillCLIGrantRepository{q: q}
}

// Grant records that actor allowed binaries for skill. Binaries are trimmed, de-duplicated and
// sorted so the row reads the same however the operator typed them.
func (r *SkillCLIGrantRepository) Grant(ctx context.Context, skill string, binaries []string, actor, reason string) error {
	clean := normalizeBinaries(binaries)
	if len(clean) == 0 {
		return fmt.Errorf("grant needs at least one binary")
	}
	name := strings.TrimSpace(skill)
	if name == "" {
		return fmt.Errorf("skill name is required")
	}
	if r.q == nil {
		return fmt.Errorf("database store not available")
	}
	wctx := core.WithDBWriter(ctx, core.DBWriterHygiene)
	contentHash, _ := r.currentSkillHash(ctx, name)
	for _, b := range clean {
		if _, err := r.q.ExecContext(wctx,
			`INSERT OR REPLACE INTO skill_cli_grants (skill, binary, actor, reason, content_hash)
			 VALUES (?, ?, ?, ?, ?)`,
			name, b, nullIfEmpty(strings.TrimSpace(actor)), nullIfEmpty(strings.TrimSpace(reason)), contentHash); err != nil {
			return err
		}
	}
	return r.append(ctx, name, clean, SkillCLIGrantGranted, actor, reason)
}

// Revoke withdraws every binary granted to skill before this row.
func (r *SkillCLIGrantRepository) Revoke(ctx context.Context, skill, actor, reason string) error {
	name := strings.TrimSpace(skill)
	if name == "" {
		return fmt.Errorf("skill name is required")
	}
	if r.q == nil {
		return fmt.Errorf("database store not available")
	}
	if _, err := r.q.ExecContext(core.WithDBWriter(ctx, core.DBWriterHygiene),
		`DELETE FROM skill_cli_grants WHERE skill = ?`, name); err != nil {
		return err
	}
	return r.append(ctx, name, nil, SkillCLIGrantRevoked, actor, reason)
}

// RecordRefusal records a write the repository turned away and the binaries it asked for. The
// refusal is in the trail because an operator deciding on a grant needs to see what asked for it.
func (r *SkillCLIGrantRepository) RecordRefusal(ctx context.Context, skill string, binaries []string, reason string) error {
	return r.append(ctx, skill, normalizeBinaries(binaries), SkillCLIGrantRefused, "", reason)
}

func (r *SkillCLIGrantRepository) append(ctx context.Context, skill string, binaries []string, decision, actor, reason string) error {
	name := strings.TrimSpace(skill)
	if name == "" {
		return fmt.Errorf("skill name is required")
	}
	if r.q == nil {
		return fmt.Errorf("database store not available")
	}
	payload, err := json.Marshal(binaries)
	if err != nil {
		return err
	}
	ctx = core.WithDBWriter(ctx, core.DBWriterHygiene)
	_, err = r.q.ExecContext(ctx,
		`INSERT INTO skill_cli_grant_events (id, skill, binaries_json, decision, actor, reason)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		NewID(), name, string(payload), decision, nullIfEmpty(strings.TrimSpace(actor)), nullIfEmpty(strings.TrimSpace(reason)))
	return err
}

// revokeIfPresent revokes active grants for skill and appends a revoked audit
// event only when at least one grant row existed (KOP-412).
func (r *SkillCLIGrantRepository) revokeIfPresent(ctx context.Context, skill, actor, reason string) error {
	name := strings.TrimSpace(skill)
	if name == "" || r.q == nil {
		return nil
	}
	res, err := r.q.ExecContext(core.WithDBWriter(ctx, core.DBWriterHygiene),
		`DELETE FROM skill_cli_grants WHERE skill = ?`, name)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil
	}
	return r.append(ctx, name, nil, SkillCLIGrantRevoked, actor, reason)
}

// bindUnboundGrants attaches contentHash to any pre-creation grant rows for
// skill whose content_hash is still empty (KOP-412).
func (r *SkillCLIGrantRepository) bindUnboundGrants(ctx context.Context, skill, contentHash string) error {
	name := strings.TrimSpace(skill)
	if name == "" || contentHash == "" || r.q == nil {
		return nil
	}
	_, err := r.q.ExecContext(core.WithDBWriter(ctx, core.DBWriterHygiene),
		`UPDATE skill_cli_grants SET content_hash = ? WHERE skill = ? AND content_hash = ''`,
		contentHash, name)
	return err
}

func (r *SkillCLIGrantRepository) currentSkillHash(ctx context.Context, skill string) (string, bool) {
	if r.q == nil {
		return "", false
	}
	var hash string
	err := r.q.QueryRowContext(ctx,
		`SELECT COALESCE(content_hash, '') FROM skills WHERE name = ?`, strings.TrimSpace(skill)).Scan(&hash)
	if err != nil {
		return "", false
	}
	return hash, true
}

// GrantedBinaries returns the binaries an operator currently allows for skill. It reads the grant
// of record, never the trail: the trail is evidence of how the state was reached, and reclaiming
// old evidence must not change what is allowed today. A grant whose recorded content_hash does
// not match the skill's current content_hash is treated as not granted (KOP-412).
func (r *SkillCLIGrantRepository) GrantedBinaries(ctx context.Context, skill string) (map[string]bool, error) {
	if r.q == nil {
		return nil, fmt.Errorf("database store not available")
	}
	name := strings.TrimSpace(skill)
	currentHash, skillExists := r.currentSkillHash(ctx, name)

	rows, err := r.q.QueryContext(ctx,
		`SELECT binary, COALESCE(content_hash, '') FROM skill_cli_grants WHERE skill = ?`, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	granted := map[string]bool{}
	for rows.Next() {
		var b, grantHash string
		if err := rows.Scan(&b, &grantHash); err != nil {
			return nil, err
		}
		if skillExists && grantHash != "" && grantHash != currentHash {
			continue
		}
		granted[b] = true
	}
	return granted, rows.Err()
}

// History returns the trail for one skill in write order. limit <= 0 returns every row, because the
// fold in GrantedBinaries is only correct over the whole trail.
func (r *SkillCLIGrantRepository) History(ctx context.Context, skill string, limit int) ([]SkillCLIGrantEvent, error) {
	if r.q == nil {
		return nil, fmt.Errorf("database store not available")
	}
	query := `SELECT id, skill, binaries_json, decision, COALESCE(actor, ''), COALESCE(reason, ''), created_at
	          FROM skill_cli_grant_events WHERE skill = ? ORDER BY rowid ASC`
	args := []any{strings.TrimSpace(skill)}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := r.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []SkillCLIGrantEvent
	for rows.Next() {
		var ev SkillCLIGrantEvent
		var payload string
		if err := rows.Scan(&ev.ID, &ev.Skill, &payload, &ev.Decision, &ev.Actor, &ev.Reason, &ev.CreatedAt); err != nil {
			return nil, err
		}
		if strings.TrimSpace(payload) != "" {
			_ = json.Unmarshal([]byte(payload), &ev.Binaries)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// UngrantedBinaries reports which of declared the operator has NOT allowed for skill. An empty
// result means every declared binary is granted. The comparison is on the exact binary name, so a
// grant for "rg" never covers "rg-wrapper".
func (r *SkillCLIGrantRepository) UngrantedBinaries(ctx context.Context, skill string, declared []string) ([]string, error) {
	granted, err := r.GrantedBinaries(ctx, skill)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, b := range normalizeBinaries(declared) {
		if !granted[b] {
			missing = append(missing, b)
		}
	}
	return missing, nil
}

func normalizeBinaries(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, b := range in {
		b = strings.TrimSpace(b)
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		out = append(out, b)
	}
	sort.Strings(out)
	return out
}
