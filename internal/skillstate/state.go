package skillstate

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"roboticus/internal/db"
)

type Skill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description,omitempty"`
	Enabled     bool   `json:"enabled"`
	Version     string `json:"version"`
	RiskLevel   string `json:"risk_level"`
	CreatedAt   string `json:"created_at"`
	UsageCount  int64  `json:"usage_count"`
	LastUsedAt  string `json:"last_used_at,omitempty"`
	Installed   bool   `json:"installed,omitempty"`
	Source      string `json:"source,omitempty"`
}

func List(ctx context.Context, store *db.Store) ([]Skill, error) {
	return list(ctx, store, true)
}

func ListStrict(ctx context.Context, store *db.Store) ([]Skill, error) {
	return list(ctx, store, false)
}

func list(ctx context.Context, store *db.Store, tolerateMissingSchema bool) ([]Skill, error) {
	if store == nil {
		return nil, nil
	}
	rows, err := db.NewRouteQueries(store).ListSkillsFull(ctx)
	if err != nil {
		if tolerateMissingSchema && isMissingSchemaError(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var skills []Skill
	for rows.Next() {
		skill, err := scanSkill(rows)
		if err != nil {
			return nil, err
		}
		skills = append(skills, skill)
	}
	return skills, rows.Err()
}

func Catalog(ctx context.Context, store *db.Store, query string) ([]Skill, error) {
	skills, err := List(ctx, store)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(strings.TrimSpace(query))
	filtered := make([]Skill, 0, len(skills))
	for _, skill := range skills {
		skill.Installed = true
		skill.Source = "registry"
		if query == "" || skillMatches(skill, query) {
			filtered = append(filtered, skill)
		}
	}
	return filtered, nil
}

func Get(ctx context.Context, store *db.Store, idOrName string) (Skill, bool, error) {
	if store == nil {
		return Skill{}, false, nil
	}
	skill, err := getByID(ctx, store, idOrName)
	if err == nil {
		return skill, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Skill{}, false, err
	}
	skills, err := List(ctx, store)
	if err != nil {
		return Skill{}, false, err
	}
	for _, skill := range skills {
		if skill.Name == idOrName {
			return skill, true, nil
		}
	}
	return Skill{}, false, nil
}

func getByID(ctx context.Context, store *db.Store, id string) (Skill, error) {
	row := db.NewRouteQueries(store).GetSkillByID(ctx, id)
	var skill Skill
	var description sql.NullString
	var lastUsed sql.NullString
	if err := row.Scan(
		&skill.ID,
		&skill.Name,
		&skill.Kind,
		&description,
		&skill.Enabled,
		&skill.Version,
		&skill.RiskLevel,
		&skill.CreatedAt,
		&skill.UsageCount,
		&lastUsed,
	); err != nil {
		return Skill{}, err
	}
	if description.Valid {
		skill.Description = description.String
	}
	if lastUsed.Valid {
		skill.LastUsedAt = lastUsed.String
	}
	return skill, nil
}

func scanSkill(rows *sql.Rows) (Skill, error) {
	var skill Skill
	var description sql.NullString
	var lastUsed sql.NullString
	if err := rows.Scan(
		&skill.ID,
		&skill.Name,
		&skill.Kind,
		&description,
		&skill.Enabled,
		&skill.Version,
		&skill.RiskLevel,
		&skill.CreatedAt,
		&skill.UsageCount,
		&lastUsed,
	); err != nil {
		return Skill{}, err
	}
	if description.Valid {
		skill.Description = description.String
	}
	if lastUsed.Valid {
		skill.LastUsedAt = lastUsed.String
	}
	return skill, nil
}

func skillMatches(skill Skill, query string) bool {
	return strings.Contains(strings.ToLower(skill.ID), query) ||
		strings.Contains(strings.ToLower(skill.Name), query) ||
		strings.Contains(strings.ToLower(skill.Kind), query) ||
		strings.Contains(strings.ToLower(skill.Description), query) ||
		strings.Contains(strings.ToLower(skill.RiskLevel), query)
}

func isMissingSchemaError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column")
}
