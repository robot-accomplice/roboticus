// Code organization: part of package skillstate, split from state.go (~500-line cap).
package skillstate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

func InstallFromCatalog(ctx context.Context, store *db.Store, cfg *core.Config, req InstallRequest) (InstallResult, error) {
	name := strings.TrimSpace(req.Name)
	content := strings.TrimSpace(req.Content)
	if name == "" || content == "" {
		return InstallResult{}, errors.New("name and content are required")
	}
	skillsDir := core.SkillsDir(cfg)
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
