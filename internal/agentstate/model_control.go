package agentstate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

var ErrInvalidModelPatch = errors.New("invalid model patch")

// ModelPatchRequest describes a roster model mutation independent of transport.
type ModelPatchRequest struct {
	Agent      string
	Model      string
	Fallbacks  []string
	ConfigPath string
}

// ModelPatchResult is the connector-agnostic projection for roster model changes.
type ModelPatchResult struct {
	Status     string   `json:"status"`
	Agent      string   `json:"agent"`
	Role       string   `json:"role"`
	OldModel   string   `json:"old_model"`
	NewModel   string   `json:"new_model"`
	ModelOrder []string `json:"model_order,omitempty"`
}

// PatchRosterModel applies orchestrator and subagent model changes through one
// shared control seam. Connectors may parse commands, but they must not own the
// branching rules for primary-agent config versus persisted subagent state.
func PatchRosterModel(ctx context.Context, store *db.Store, cfg *core.Config, req ModelPatchRequest) (ModelPatchResult, error) {
	agent := strings.TrimSpace(req.Agent)
	model := strings.TrimSpace(req.Model)
	if agent == "" {
		return ModelPatchResult{}, fmt.Errorf("%w: agent is required", ErrInvalidModelPatch)
	}
	if model == "" {
		return ModelPatchResult{}, fmt.Errorf("%w: model is required", ErrInvalidModelPatch)
	}
	if cfg != nil && matchesPrimaryAgent(agent, cfg) {
		oldModel := strings.TrimSpace(cfg.Models.Primary)
		if oldModel == "" {
			oldModel = "auto"
		}
		fallbacks := normalizeFallbacks(req.Fallbacks, model)
		patch := map[string]any{
			"models": map[string]any{
				"primary":   model,
				"fallbacks": fallbacks,
			},
		}
		if _, err := core.ApplyConfigPatchAtPathWithOptions(ctx, store, req.ConfigPath, patch, core.ConfigPatchOptions{}); err != nil {
			return ModelPatchResult{}, err
		}
		cfg.Models.Primary = model
		cfg.Models.Fallback = fallbacks
		return ModelPatchResult{
			Status:     "patched",
			Agent:      strings.ToLower(primaryNameOrFallback(cfg)),
			Role:       "orchestrator",
			OldModel:   oldModel,
			NewModel:   model,
			ModelOrder: append([]string{model}, fallbacks...),
		}, nil
	}
	if store == nil {
		return ModelPatchResult{}, fmt.Errorf("%w: store is required for subagent model patch", ErrInvalidModelPatch)
	}
	repo := db.NewAgentsRepository(store)
	if err := repo.UpdateModel(ctx, agent, model, ""); err != nil {
		return ModelPatchResult{}, err
	}
	return ModelPatchResult{
		Status:   "patched",
		Agent:    agent,
		Role:     "subagent",
		NewModel: model,
	}, nil
}

func matchesPrimaryAgent(agent string, cfg *core.Config) bool {
	agent = strings.ToLower(strings.TrimSpace(agent))
	if agent == "" || cfg == nil {
		return false
	}
	if agent == strings.ToLower(primaryNameOrFallback(cfg)) {
		return true
	}
	return cfg.Agent.ID != "" && agent == strings.ToLower(cfg.Agent.ID)
}

func primaryNameOrFallback(cfg *core.Config) string {
	if cfg != nil && strings.TrimSpace(cfg.Agent.Name) != "" {
		return strings.TrimSpace(cfg.Agent.Name)
	}
	return "roboticus"
}

func normalizeFallbacks(values []string, primary string) []string {
	out := make([]string, 0, len(values))
	seen := map[string]bool{primary: true}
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
