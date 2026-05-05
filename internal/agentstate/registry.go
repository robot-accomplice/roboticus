package agentstate

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// BuildRegistryView is the shared roster composition seam for operator agent
// inventory surfaces. Callers may project the returned rows differently, but
// they must not independently reconstruct orchestrator/subagent truth.
func BuildRegistryView(ctx context.Context, store *db.Store, cfg *core.Config) ([]map[string]any, error) {
	rq := db.NewRouteQueries(store)

	primaryName := "roboticus"
	primaryID := "default"
	primaryModel := "auto"
	if cfg != nil {
		if cfg.Agent.Name != "" {
			primaryName = cfg.Agent.Name
		}
		if cfg.Agent.ID != "" {
			primaryID = cfg.Agent.ID
		}
		if cfg.Models.Primary != "" {
			primaryModel = cfg.Models.Primary
		}
	}

	primaryState, primaryActivity := PrimaryRuntimeState(ctx, rq)

	agents := []map[string]any{
		{
			"name":         strings.ToLower(primaryName),
			"display_name": primaryName,
			"id":           primaryID,
			"model":        primaryModel,
			"enabled":      true,
			"state":        primaryState,
			"status":       primaryState,
			"activity":     primaryActivity,
			"color":        "#6366f1",
			"role":         "orchestrator",
		},
	}

	allSkillNames, err := ListSkillNames(ctx, rq)
	if err != nil {
		allSkillNames = []string{}
	}
	subagents, _, _, _, err := BuildSubagentRosterCards(ctx, rq, allSkillNames, primaryName)
	if err != nil {
		return agents, err
	}
	agents = append(agents, subagents...)
	return agents, nil
}

// BuildSubagentRegistryView returns the persisted subagent inventory using the
// same normalized projection as the full registry.
func BuildSubagentRegistryView(ctx context.Context, store *db.Store, supervisor string) ([]map[string]any, error) {
	rq := db.NewRouteQueries(store)
	allSkillNames, err := ListSkillNames(ctx, rq)
	if err != nil {
		allSkillNames = []string{}
	}
	subagents, _, _, _, err := BuildSubagentRosterCards(ctx, rq, allSkillNames, supervisor)
	return subagents, err
}

// ListSkillNames reads the loaded skill names used for shared-skill metadata.
func ListSkillNames(ctx context.Context, rq *db.RouteQueries) ([]string, error) {
	skillRows, err := rq.ListSkillNamesAndKinds(ctx)
	if err != nil {
		return []string{}, err
	}
	defer func() { _ = skillRows.Close() }()

	names := make([]string, 0)
	for skillRows.Next() {
		var name, kind string
		var enabled bool
		if err := skillRows.Scan(&name, &kind, &enabled); err != nil {
			return []string{}, err
		}
		names = append(names, name)
	}
	if names == nil {
		names = []string{}
	}
	return names, skillRows.Err()
}

// BuildSubagentRosterCards returns the normalized subagent read model shared by
// roster, workspace, API, and local CLI inventory surfaces.
func BuildSubagentRosterCards(ctx context.Context, rq *db.RouteQueries, allSkillNames []string, supervisor string) ([]map[string]any, []string, int, int, error) {
	rows, err := rq.ListSubAgentRosterEnriched(ctx)
	if err != nil {
		return []map[string]any{}, []string{}, 0, 0, err
	}
	defer func() { _ = rows.Close() }()

	subTotal, subRunning := 0, 0
	var subordinateNames []string
	var subagentCards []map[string]any
	for rows.Next() {
		var name, displayName, model, sourceRole, description string
		var fallbackJSON, skillsJSON string
		var enabled bool
		var sessionCount int
		var lastUsedAt, status *string
		if err := rows.Scan(&name, &displayName, &model, &enabled,
			&sourceRole, &description, &fallbackJSON, &skillsJSON,
			&sessionCount, &lastUsedAt, &status); err != nil {
			continue
		}
		subTotal++
		if enabled {
			subRunning++
		}
		subordinateNames = append(subordinateNames, name)

		var fallbackModels []string
		_ = json.Unmarshal([]byte(fallbackJSON), &fallbackModels)
		if fallbackModels == nil {
			fallbackModels = []string{}
		}

		var fixedSkills []string
		_ = json.Unmarshal([]byte(skillsJSON), &fixedSkills)
		if fixedSkills == nil {
			fixedSkills = []string{}
		}

		statusStr := "stopped"
		if status != nil {
			statusStr = *status
		}
		stateStr := subagentState(enabled, statusStr)

		entry := map[string]any{
			"id":              name,
			"name":            name,
			"display_name":    displayName,
			"model":           model,
			"resolved_model":  model,
			"model_mode":      "assigned",
			"enabled":         enabled,
			"role":            "subagent",
			"source_role":     sourceRole,
			"description":     description,
			"color":           "",
			"fallback_models": fallbackModels,
			"fixed_skills":    fixedSkills,
			"shared_skills":   allSkillNames,
			"skills":          fixedSkills,
			"session_count":   sessionCount,
			"supervisor":      strings.ToLower(supervisor),
			"state":           stateStr,
			"activity":        subagentActivity(stateStr),
			"status":          statusStr,
		}
		if lastUsedAt != nil {
			entry["last_used_at"] = *lastUsedAt
		}
		subagentCards = append(subagentCards, entry)
	}
	if subagentCards == nil {
		subagentCards = []map[string]any{}
	}
	if subordinateNames == nil {
		subordinateNames = []string{}
	}
	return subagentCards, subordinateNames, subTotal, subRunning, rows.Err()
}

// PrimaryRuntimeState reports the orchestrator's current operator-visible
// runtime state using recent trace activity.
func PrimaryRuntimeState(ctx context.Context, rq *db.RouteQueries) (state string, activity string) {
	if active, err := rq.HasRecentActivity(ctx, 30); err == nil && active {
		return "running", "inference"
	} else if err != nil {
		log.Warn().Err(err).Msg("failed to query recent agent activity")
	}
	return "sleeping", "idle"
}

func subagentState(enabled bool, status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	if !enabled {
		return "stopped"
	}
	switch status {
	case "running", "working":
		return "running"
	case "error", "failed", "unhealthy":
		return "unhealthy"
	case "stopped", "disabled":
		return "stopped"
	default:
		return "idle"
	}
}

func subagentActivity(state string) string {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running", "working":
		return "working"
	default:
		return "idle"
	}
}
