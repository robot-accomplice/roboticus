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

// ReadRoster returns the rich operator roster shared by REST and websocket
// surfaces.
func ReadRoster(ctx context.Context, store *db.Store, cfg *core.Config) map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg == nil {
		defaultCfg := core.DefaultConfig()
		cfg = &defaultCfg
	}
	rq := db.NewRouteQueries(store)

	workspaceDir := cfg.Agent.Workspace
	if workspaceDir == "" {
		workspaceDir = core.ConfigDir()
	}
	osConfig, _ := core.LoadOsConfig(workspaceDir, cfg.Personality.OSPath)
	fwConfig, _ := core.LoadFirmwareConfig(workspaceDir, cfg.Personality.FirmwarePath)
	dirConfig, _ := core.LoadDirectivesConfig(workspaceDir, "")

	allSkillNames, skillBreakdown, totalSkills, enabledSkills := rosterSkillBreakdown(ctx, rq)
	primaryName := primaryNameOrDefault(cfg)
	subagentCards, subordinateNames, subTotal, subRunning, rosterErr := BuildSubagentRosterCards(ctx, rq, allSkillNames, primaryName)
	if rosterErr != nil {
		subagentCards = []map[string]any{}
		subordinateNames = []string{}
		subTotal = 0
		subRunning = 0
	}

	capabilities := []string{"orchestrate-subagents", "assign-tasks", "select-subagent-model"}
	if cfg.Agent.DelegationEnabled {
		capabilities = append(capabilities, "delegate-tasks")
	}
	primaryModel := cfg.Models.Primary
	if primaryModel == "" {
		primaryModel = "auto"
	}
	primaryState, primaryActivity := PrimaryRuntimeState(ctx, rq)
	primaryCard := map[string]any{
		"id":              cfg.Agent.ID,
		"name":            strings.ToLower(primaryName),
		"display_name":    primaryName,
		"role":            "orchestrator",
		"model":           primaryModel,
		"enabled":         true,
		"state":           primaryState,
		"status":          primaryState,
		"activity":        primaryActivity,
		"color":           "#6366f1",
		"description":     rosterDescription(osConfig),
		"voice":           rosterVoice(osConfig),
		"missions":        rosterMissions(dirConfig),
		"firmware_rules":  rosterFirmwareRules(fwConfig),
		"skills":          allSkillNames,
		"skill_breakdown": skillBreakdown,
		"capabilities":    capabilities,
		"subordinates":    subordinateNames,
		"fallback_models": cfg.Models.Fallback,
		"stats": map[string]int{
			"subordinate_count":    subTotal,
			"running_subordinates": subRunning,
			"total_skills":         totalSkills,
			"enabled_skills":       enabledSkills,
		},
	}
	roster := append([]map[string]any{primaryCard}, subagentCards...)
	modelProxies := []string{}
	modelProxyCount := 0
	for name, p := range cfg.Providers {
		if p.IsLocal {
			modelProxies = append(modelProxies, name)
			modelProxyCount++
		}
	}
	taskableCount := 0
	for _, sa := range subagentCards {
		if en, ok := sa["enabled"].(bool); ok && en {
			taskableCount++
		}
	}
	return map[string]any{
		"roster":                  roster,
		"count":                   len(roster),
		"taskable_subagent_count": taskableCount,
		"model_proxy_count":       modelProxyCount,
		"model_proxies":           modelProxies,
	}
}

// ReadSubagents returns the registered subagent projection shared by REST and
// websocket surfaces.
func ReadSubagents(ctx context.Context, store *db.Store) (map[string]any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rq := db.NewRouteQueries(store)
	allSkillNames, err := ListSkillNames(ctx, rq)
	if err != nil {
		return nil, err
	}
	agents, _, _, _, rosterErr := BuildSubagentRosterCards(ctx, rq, allSkillNames, "orchestrator")
	if rosterErr != nil {
		return nil, rosterErr
	}
	return map[string]any{"agents": agents}, nil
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

func rosterSkillBreakdown(ctx context.Context, rq *db.RouteQueries) ([]string, map[string][]string, int, int) {
	allSkillNames := []string{}
	skillBreakdown := map[string][]string{}
	totalSkills := 0
	enabledSkills := 0
	skillRows, err := rq.ListSkillNamesAndKinds(ctx)
	if err != nil {
		return allSkillNames, skillBreakdown, totalSkills, enabledSkills
	}
	defer func() { _ = skillRows.Close() }()
	for skillRows.Next() {
		var name, kind string
		var enabled bool
		if skillRows.Scan(&name, &kind, &enabled) == nil {
			allSkillNames = append(allSkillNames, name)
			skillBreakdown[kind] = append(skillBreakdown[kind], name)
			totalSkills++
			if enabled {
				enabledSkills++
			}
		}
	}
	return allSkillNames, skillBreakdown, totalSkills, enabledSkills
}

func rosterVoice(osConfig core.OsConfig) map[string]string {
	voice := map[string]string{
		"formality":     osConfig.Voice.Formality,
		"proactiveness": osConfig.Voice.Proactiveness,
		"verbosity":     osConfig.Voice.Verbosity,
		"humor":         osConfig.Voice.Humor,
		"domain":        osConfig.Voice.Domain,
	}
	defaults := map[string]string{
		"formality": "balanced", "proactiveness": "suggest",
		"verbosity": "concise", "humor": "dry", "domain": "general",
	}
	for k, d := range defaults {
		if voice[k] == "" {
			voice[k] = d
		}
	}
	return voice
}

func rosterMissions(dirConfig core.DirectivesConfig) []map[string]string {
	missions := make([]map[string]string, 0, len(dirConfig.Missions))
	for _, m := range dirConfig.Missions {
		missions = append(missions, map[string]string{
			"name":        m.Name,
			"description": m.Description,
			"priority":    m.Priority,
			"timeframe":   m.Timeframe,
		})
	}
	return missions
}

func rosterFirmwareRules(fwConfig core.FirmwareConfig) []string {
	fwRules := make([]string, 0, len(fwConfig.Rules))
	for _, rule := range fwConfig.Rules {
		prefix := ""
		switch rule.RuleType {
		case "must":
			prefix = "MUST: "
		case "must_not":
			prefix = "MUST NOT: "
		}
		fwRules = append(fwRules, prefix+rule.Rule)
	}
	return fwRules
}

func rosterDescription(osConfig core.OsConfig) string {
	for _, src := range []string{osConfig.PromptText, osConfig.Voice.PromptText} {
		if src != "" {
			if first := strings.SplitN(src, "\n", 2)[0]; first != "" {
				return first
			}
		}
	}
	return "Primary orchestrator agent"
}

func primaryNameOrDefault(cfg *core.Config) string {
	if cfg != nil && cfg.Agent.Name != "" {
		return cfg.Agent.Name
	}
	return "roboticus"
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
