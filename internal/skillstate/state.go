package skillstate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	agentskills "roboticus/internal/agent/skills"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

const (
	skillSourceExtMarkdown = ".md"
	skillSourceExtYAML     = ".yaml"
	skillSourceExtYML      = ".yml"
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
	SourcePath  string `json:"source_path,omitempty"`
}

type ReloadResult struct {
	Loaded []string `json:"loaded"`
	Count  int      `json:"count"`
	Note   string   `json:"note"`
}

type InstallRequest struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type InstallResult struct {
	Status string `json:"status"`
	Name   string `json:"name"`
	Path   string `json:"path"`
}

type SourceResult struct {
	Status     string `json:"status"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	SourcePath string `json:"source_path"`
	Content    string `json:"content"`
}

type SourceUpdateRequest struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

type UpdateRequest struct {
	Description *string `json:"description,omitempty"`
	RiskLevel   *string `json:"risk_level,omitempty"`
	Version     *string `json:"version,omitempty"`
}

type MutationResult struct {
	Status string `json:"status"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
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

func InstallFromCatalog(ctx context.Context, store *db.Store, cfg *core.Config, req InstallRequest) (InstallResult, error) {
	name := strings.TrimSpace(req.Name)
	content := strings.TrimSpace(req.Content)
	if name == "" || content == "" {
		return InstallResult{}, errors.New("name and content are required")
	}
	skillsDir := filepath.Join(core.ConfigDir(), "skills")
	if cfg != nil && strings.TrimSpace(cfg.Skills.Directory) != "" {
		skillsDir = cfg.Skills.Directory
	}
	path, err := db.NewInstaller(store, skillsDir).Install(ctx, name, req.Content)
	if err != nil {
		return InstallResult{}, err
	}
	return InstallResult{Status: "installed", Name: name, Path: path}, nil
}

func ActivateCatalogSkill(ctx context.Context, store *db.Store, name string) (MutationResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return MutationResult{}, errors.New("name is required")
	}
	if err := db.NewSkillsRepository(store).SetEnabled(ctx, name, true); err != nil {
		return MutationResult{}, err
	}
	return MutationResult{Status: "activated", Name: name}, nil
}

func Update(ctx context.Context, store *db.Store, id string, req UpdateRequest) (MutationResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return MutationResult{}, errors.New("skill id is required")
	}
	repo := db.NewSkillsRepository(store)
	if req.Description != nil {
		if err := repo.UpdateField(ctx, id, "description", *req.Description); err != nil {
			return MutationResult{}, err
		}
	}
	if req.RiskLevel != nil {
		if err := repo.UpdateField(ctx, id, "risk_level", *req.RiskLevel); err != nil {
			return MutationResult{}, err
		}
	}
	if req.Version != nil {
		if err := repo.UpdateField(ctx, id, "version", *req.Version); err != nil {
			return MutationResult{}, err
		}
	}
	return MutationResult{Status: "updated", ID: id}, nil
}

func ReadSource(ctx context.Context, store *db.Store, cfg *core.Config, id string) (SourceResult, error) {
	row, err := skillRowByID(ctx, store, id)
	if err != nil {
		return SourceResult{}, err
	}
	path, err := confinedSkillSourcePath(cfg, row.SourcePath)
	if err != nil {
		return SourceResult{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return SourceResult{}, err
	}
	return SourceResult{
		Status:     "loaded",
		ID:         row.ID,
		Name:       row.Name,
		SourcePath: path,
		Content:    string(data),
	}, nil
}

func UpdateSource(ctx context.Context, store *db.Store, cfg *core.Config, req SourceUpdateRequest) (SourceResult, error) {
	if strings.TrimSpace(req.Content) == "" {
		return SourceResult{}, errors.New("skill source content is required")
	}
	row, err := skillRowByID(ctx, store, req.ID)
	if err != nil {
		return SourceResult{}, err
	}
	path, err := confinedSkillSourcePath(cfg, row.SourcePath)
	if err != nil {
		return SourceResult{}, err
	}
	if err := os.WriteFile(path, []byte(req.Content), 0o600); err != nil {
		return SourceResult{}, err
	}
	sum := sha256.Sum256([]byte(req.Content))
	if err := db.NewSkillsRepository(store).UpdateContentHashByID(ctx, row.ID, hex.EncodeToString(sum[:])); err != nil {
		return SourceResult{}, err
	}
	return SourceResult{
		Status:     "updated",
		ID:         row.ID,
		Name:       row.Name,
		SourcePath: path,
		Content:    req.Content,
	}, nil
}

func Delete(ctx context.Context, store *db.Store, id string) (MutationResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return MutationResult{}, errors.New("skill id is required")
	}
	affected, err := db.NewSkillsRepository(store).DeleteByID(ctx, id)
	if err != nil {
		return MutationResult{}, err
	}
	if affected == 0 {
		return MutationResult{}, db.ErrNoRowsAffected
	}
	return MutationResult{Status: "deleted", ID: id}, nil
}

func Toggle(ctx context.Context, store *db.Store, id string) (MutationResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return MutationResult{}, errors.New("skill id is required")
	}
	affected, err := db.NewSkillsRepository(store).ToggleByID(ctx, id)
	if err != nil {
		return MutationResult{}, err
	}
	if affected == 0 {
		return MutationResult{}, db.ErrNoRowsAffected
	}
	return MutationResult{Status: "toggled", ID: id}, nil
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
		&skill.SourcePath,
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

func skillRowByID(ctx context.Context, store *db.Store, id string) (db.SkillRow, error) {
	id = strings.TrimSpace(id)
	if store == nil {
		return db.SkillRow{}, errors.New("skills database is not configured")
	}
	if id == "" {
		return db.SkillRow{}, errors.New("skill id is required")
	}
	rows, err := db.NewSkillsRepository(store).List(ctx, "")
	if err != nil {
		return db.SkillRow{}, err
	}
	for _, row := range rows {
		if row.ID == id || row.Name == id {
			return row, nil
		}
	}
	return db.SkillRow{}, sql.ErrNoRows
}

func confinedSkillSourcePath(cfg *core.Config, sourcePath string) (string, error) {
	sourcePath = strings.TrimSpace(sourcePath)
	if sourcePath == "" {
		return "", errors.New("skill source path is not recorded")
	}
	if ext := strings.ToLower(filepath.Ext(sourcePath)); ext != skillSourceExtMarkdown && ext != skillSourceExtYAML && ext != skillSourceExtYML {
		return "", fmt.Errorf("unsupported skill source extension: %s", ext)
	}
	cleanSource, err := filepath.Abs(filepath.Clean(sourcePath))
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(cleanSource)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("skill source path is a directory")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("skill source path must not be a symlink")
	}
	for _, root := range skillDirs(cfg) {
		cleanRoot, err := filepath.Abs(filepath.Clean(root))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(cleanRoot, cleanSource)
		if err != nil {
			continue
		}
		if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)) {
			return cleanSource, nil
		}
	}
	return "", errors.New("skill source path is outside the configured skills directory")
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
		&skill.SourcePath,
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
