package skillstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	agentskills "roboticus/internal/agent/skills"
	"roboticus/internal/core"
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

type ReloadResult struct {
	Loaded []string `json:"loaded"`
	Count  int      `json:"count"`
	Note   string   `json:"note"`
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

func ReconcileFromDisk(ctx context.Context, store *db.Store, cfg *core.Config) (ReloadResult, error) {
	if store == nil {
		return ReloadResult{}, errors.New("skills database is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	loader := agentskills.NewLoader()
	loaded := make([]*agentskills.Skill, 0)
	for _, dir := range skillDirs(cfg) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return ReloadResult{}, err
		}
		loaded = append(loaded, loader.LoadFromDir(dir)...)
	}

	repo := db.NewSkillsRepository(store)
	names := make([]string, 0, len(loaded))
	seen := map[string]struct{}{}
	for _, skill := range loaded {
		if skill == nil || strings.TrimSpace(skill.Name()) == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(skill.Name()))
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if err := repo.UpsertDiscovered(ctx, discoveredSkillRow(skill)); err != nil {
			return ReloadResult{}, err
		}
		names = append(names, skill.Name())
	}
	return ReloadResult{
		Loaded: names,
		Count:  len(names),
		Note:   "skill files reconciled into the local registry; restart or use the daemon reload control for an already-running daemon to refresh in-memory matcher state",
	}, nil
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

func skillDirs(cfg *core.Config) []string {
	seen := map[string]struct{}{}
	var dirs []string
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		dirs = append(dirs, clean)
	}
	if cfg != nil {
		configured := strings.TrimSpace(cfg.Skills.Directory)
		add(configured)
		if configured == "" || sameCleanPath(configured, cfg.Agent.Workspace) {
			add(filepath.Join(core.ConfigDir(), "skills"))
		}
	}
	if len(dirs) == 0 {
		add(filepath.Join(core.ConfigDir(), "skills"))
	}
	return dirs
}

func sameCleanPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	return a != "" && b != "" && filepath.Clean(a) == filepath.Clean(b)
}

func discoveredSkillRow(skill *agentskills.Skill) db.DiscoveredSkillRow {
	kind := "instruction"
	if skill.Type == agentskills.Structured {
		kind = "structured"
	}
	triggersJSON, _ := json.Marshal(skill.Manifest.Triggers.Keywords)
	toolNames := make([]string, 0, len(skill.Manifest.ToolChain))
	for _, step := range skill.Manifest.ToolChain {
		if name := strings.TrimSpace(step.ToolName); name != "" {
			toolNames = append(toolNames, name)
		}
	}
	toolChainJSON, _ := json.Marshal(toolNames)
	return db.DiscoveredSkillRow{
		Name:           skill.Name(),
		Kind:           kind,
		Description:    skill.Manifest.Description,
		SourcePath:     skill.SourcePath,
		ContentHash:    skill.Hash,
		TriggersJSON:   string(triggersJSON),
		ToolChainJSON:  string(toolChainJSON),
		Version:        skill.Manifest.Version,
		Author:         skill.Manifest.Author,
		RegistrySource: "local",
	}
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
