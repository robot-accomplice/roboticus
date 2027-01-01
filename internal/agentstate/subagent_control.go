package agentstate

import (
	"context"
	"errors"
	"strings"

	"roboticus/internal/db"
)

type SubagentMutationRequest struct {
	Name           string   `json:"name"`
	DisplayName    string   `json:"display_name,omitempty"`
	Model          string   `json:"model"`
	Role           string   `json:"role,omitempty"`
	Description    string   `json:"description,omitempty"`
	FixedSkills    []string `json:"fixed_skills,omitempty"`
	Capabilities   []string `json:"capabilities,omitempty"`
	FallbackModels []string `json:"fallback_models,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type SubagentMutationResult struct {
	Status string `json:"status"`
	Name   string `json:"name,omitempty"`
}

func CreateSubagent(ctx context.Context, store *db.Store, req SubagentMutationRequest) (SubagentMutationResult, error) {
	spec, err := subagentSpecFromRequest(req, nil)
	if err != nil {
		return SubagentMutationResult{}, err
	}
	if req.Enabled == nil {
		spec.Enabled = true
	}
	if _, _, err := db.NewSubagentCompositionRepository(store).Upsert(ctx, spec); err != nil {
		return SubagentMutationResult{}, err
	}
	return SubagentMutationResult{Status: "created", Name: spec.Name}, nil
}

func UpdateSubagent(ctx context.Context, store *db.Store, name string, req SubagentMutationRequest) (SubagentMutationResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return SubagentMutationResult{}, errors.New("subagent name is required")
	}
	repo := db.NewSubagentCompositionRepository(store)
	existing, err := repo.GetByName(ctx, name)
	if err != nil {
		return SubagentMutationResult{}, err
	}
	if existing == nil {
		return SubagentMutationResult{}, db.ErrNoRowsAffected
	}
	spec, err := subagentSpecFromRequest(req, existing)
	if err != nil {
		return SubagentMutationResult{}, err
	}
	spec.Name = name
	spec.ID = existing.ID
	if _, _, err := repo.Upsert(ctx, spec); err != nil {
		return SubagentMutationResult{}, err
	}
	return SubagentMutationResult{Status: "updated", Name: name}, nil
}

func ToggleSubagent(ctx context.Context, store *db.Store, name string) (SubagentMutationResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return SubagentMutationResult{}, errors.New("subagent name is required")
	}
	if err := db.NewAgentsRepository(store).ToggleEnabled(ctx, name); err != nil {
		return SubagentMutationResult{}, err
	}
	return SubagentMutationResult{Status: "toggled", Name: name}, nil
}

func DeleteSubagent(ctx context.Context, store *db.Store, name string) (SubagentMutationResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return SubagentMutationResult{}, errors.New("subagent name is required")
	}
	affected, err := db.NewAgentsRepository(store).DeleteByName(ctx, name)
	if err != nil {
		return SubagentMutationResult{}, err
	}
	if affected == 0 {
		return SubagentMutationResult{}, db.ErrNoRowsAffected
	}
	return SubagentMutationResult{Status: "deleted", Name: name}, nil
}

func subagentSpecFromRequest(req SubagentMutationRequest, existing *db.SubagentSpec) (db.SubagentSpec, error) {
	spec := db.SubagentSpec{}
	if existing != nil {
		spec = *existing
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		spec.Name = name
	}
	if strings.TrimSpace(spec.Name) == "" {
		return db.SubagentSpec{}, errors.New("subagent name is required")
	}
	if display := strings.TrimSpace(req.DisplayName); display != "" {
		spec.DisplayName = display
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		spec.Model = model
	}
	if role := strings.TrimSpace(req.Role); role != "" {
		spec.Role = role
	}
	if req.Description != "" {
		spec.Description = req.Description
	}
	if req.FixedSkills != nil {
		spec.FixedSkills = cleanStringList(req.FixedSkills)
	} else if req.Capabilities != nil {
		spec.FixedSkills = cleanStringList(req.Capabilities)
	}
	if req.FallbackModels != nil {
		spec.FallbackModels = cleanStringList(req.FallbackModels)
	}
	if req.Enabled != nil {
		spec.Enabled = *req.Enabled
	}
	return spec, nil
}

func cleanStringList(values []string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}
