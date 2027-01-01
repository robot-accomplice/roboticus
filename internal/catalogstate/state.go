package catalogstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/appstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/plugin"
	"roboticus/internal/themestate"
)

const (
	catalogStatusAvailable     = "available"
	catalogStatusEmpty         = "empty"
	catalogStatusUnavailable   = "unavailable"
	catalogStatusNotConfigured = "not_configured"
)

func ReadSkillsCatalog(ctx context.Context, store *db.Store, reg *plugin.Registry, cfg *core.Config) map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	skills := readSkills(ctx, store)
	plugins, pluginStatus := readPlugins(ctx, reg, cfg)
	apps := readApps()
	return map[string]any{
		"skills":  skills,
		"plugins": plugins,
		"apps":    apps,
		"themes":  themestate.CatalogOnly(ctx, store),
		"status": map[string]any{
			"skills":  skillsCatalogStatus(skills),
			"plugins": pluginStatus,
		},
	}
}

func readSkills(ctx context.Context, store *db.Store) []map[string]any {
	skills := make([]map[string]any, 0)
	if store == nil {
		return skills
	}
	rows, err := db.NewRouteQueries(store).ListSkillsAll(ctx)
	if err != nil {
		return skills
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, name, kind, description, version, riskLevel, createdAt string
		var lastUsed sql.NullString
		var usageCount int64
		var enabled bool
		if err := rows.Scan(&id, &name, &kind, &description, &version, &riskLevel, &enabled, &createdAt, &usageCount, &lastUsed); err != nil {
			continue
		}
		row := map[string]any{
			"id":          id,
			"name":        name,
			"kind":        kind,
			"description": description,
			"version":     version,
			"risk_level":  riskLevel,
			"enabled":     enabled,
			"installed":   true,
			"source":      "registry",
			"created_at":  createdAt,
			"usage_count": usageCount,
		}
		if lastUsed.Valid {
			row["last_used_at"] = lastUsed.String
		}
		skills = append(skills, row)
	}
	return skills
}

func skillsCatalogStatus(skills []map[string]any) map[string]any {
	if len(skills) == 0 {
		return map[string]any{
			"state":   catalogStatusEmpty,
			"message": "No registry skills are installed in the local skills catalog.",
			"count":   0,
		}
	}
	return map[string]any{
		"state":   catalogStatusAvailable,
		"message": "Registry skills are available from the local skills catalog.",
		"count":   len(skills),
	}
}

func readPlugins(ctx context.Context, reg *plugin.Registry, cfg *core.Config) ([]map[string]any, map[string]any) {
	installedNames := make(map[string]bool)
	plugins := make([]map[string]any, 0)
	if reg != nil {
		for _, p := range reg.List() {
			installedNames[strings.ToLower(p.Name)] = true
			plugins = append(plugins, map[string]any{
				"name":      p.Name,
				"version":   p.Version,
				"status":    p.Status,
				"tools":     p.Tools,
				"installed": true,
				"source":    "local",
			})
		}
	}
	status := map[string]any{
		"state":   catalogStatusNotConfigured,
		"message": "No remote plugin catalog is configured.",
		"count":   0,
	}
	if cfg != nil && strings.TrimSpace(cfg.Plugins.CatalogURL) != "" {
		status = fetchRemotePluginCatalog(ctx, cfg.Plugins.CatalogURL, installedNames, &plugins)
	}
	if len(plugins) == 0 || allLocal(plugins) {
		fallbackCount := 0
		for _, fp := range fallbackPluginCatalog {
			if installedNames[strings.ToLower(fp.Name)] {
				continue
			}
			fallbackCount++
			plugins = append(plugins, map[string]any{
				"name":          fp.Name,
				"version":       fp.Version,
				"description":   fp.Description,
				"author":        fp.Author,
				"tier":          fp.Tier,
				"permissions":   fp.Permissions,
				"risk_level":    fp.RiskLevel,
				"installed":     false,
				"source":        "catalog",
				"source_url":    fp.SourceURL,
				"source_subdir": fp.SourceSubdir,
			})
		}
		status["fallback_used"] = fallbackCount > 0
		status["fallback_count"] = fallbackCount
		// The message says what the catalog fetch did; the dashboard adds that fallback plugins are
		// shown from fallback_used. Both used to say it, and the notice repeated itself.
		if status["state"] == catalogStatusAvailable && fallbackCount > 0 {
			status["message"] = "Remote plugin catalog returned no installable entries."
		}
	}
	status["count"] = len(plugins)
	return plugins, status
}

func readApps() []map[string]any {
	installed := installedAppNames()
	apps := make([]map[string]any, 0, len(fallbackAppCatalog))
	for _, a := range fallbackAppCatalog {
		apps = append(apps, map[string]any{
			"name":              a.Name,
			"version":           a.Version,
			"description":       a.Description,
			"author":            a.Author,
			"agent_name":        a.AgentName,
			"tier":              a.Tier,
			"min_model_params":  a.MinModelParams,
			"recommended_model": a.RecommendedModel,
			"skills_count":      a.SkillsCount,
			"subagents_count":   a.SubagentsCount,
			"source":            "catalog",
			"installed":         installed[a.Name],
		})
	}
	return apps
}

// installedAppNames returns the set of app names already installed as profiles,
// from the apps registry, so the catalog can reflect installed state.
func installedAppNames() map[string]bool {
	out := map[string]bool{}
	reg, err := appstate.ReadRegistry(core.ProfilesRoot())
	if err != nil {
		return out
	}
	for _, a := range reg {
		out[a.Name] = true
	}
	return out
}

func fetchRemotePluginCatalog(ctx context.Context, catalogURL string, installedNames map[string]bool, plugins *[]map[string]any) map[string]any {
	url := strings.TrimSpace(catalogURL)
	status := map[string]any{
		"url":   url,
		"state": catalogStatusUnavailable,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		log.Debug().Err(err).Str("url", catalogURL).Msg("plugin catalog request creation failed")
		status["message"] = "Plugin catalog URL is invalid."
		status["error"] = err.Error()
		return status
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		log.Debug().Err(err).Str("url", catalogURL).Msg("plugin catalog fetch failed (non-fatal)")
		status["message"] = "Plugin catalog could not be reached."
		status["error"] = err.Error()
		return status
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		log.Debug().Int("status", resp.StatusCode).Str("url", catalogURL).Msg("plugin catalog returned non-200")
		status["message"] = fmt.Sprintf("Plugin catalog returned HTTP %d.", resp.StatusCode)
		status["error"] = http.StatusText(resp.StatusCode)
		return status
	}

	var catalog []catalogPlugin
	if err := json.NewDecoder(resp.Body).Decode(&catalog); err != nil {
		log.Debug().Err(err).Msg("plugin catalog JSON decode failed")
		status["message"] = "Plugin catalog response could not be parsed."
		status["error"] = err.Error()
		return status
	}
	installableCount := 0
	for _, entry := range catalog {
		isInstalled := installedNames[strings.ToLower(entry.Name)]
		if strings.TrimSpace(entry.SourceURL) != "" {
			installableCount++
		}
		*plugins = append(*plugins, map[string]any{
			"name":          entry.Name,
			"version":       entry.Version,
			"description":   entry.Description,
			"author":        entry.Author,
			"tier":          entry.Tier,
			"permissions":   entry.Permissions,
			"risk_level":    entry.RiskLevel,
			"installed":     isInstalled,
			"source":        "catalog",
			"source_url":    entry.SourceURL,
			"source_subdir": entry.SourceSubdir,
		})
	}
	if len(catalog) == 0 {
		status["state"] = catalogStatusEmpty
		status["message"] = "Remote plugin catalog is reachable but empty."
		status["remote_count"] = 0
		return status
	}
	status["state"] = catalogStatusAvailable
	status["remote_count"] = len(catalog)
	status["installable_count"] = installableCount
	if installableCount == 0 {
		status["message"] = "Remote plugin catalog loaded, but its entries do not publish install sources."
	} else {
		status["message"] = "Remote plugin catalog loaded."
	}
	return status
}

func allLocal(plugins []map[string]any) bool {
	for _, p := range plugins {
		if source, _ := p["source"].(string); source != "local" {
			return false
		}
	}
	return true
}

type catalogPlugin struct {
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Description  string   `json:"description"`
	Author       string   `json:"author"`
	Tier         string   `json:"tier"`
	Permissions  []string `json:"permissions"`
	RiskLevel    string   `json:"risk_level"`
	SourceURL    string   `json:"source_url"`
	SourceSubdir string   `json:"source_subdir"`
}

var fallbackPluginCatalog = []catalogPlugin{
	{Name: "codex-cli", Version: "1.0.0", Description: "Claude Code / Codex CLI integration for autonomous coding tasks", Author: "Robot Accomplice AG", Tier: "official", Permissions: []string{"exec", "filesystem", "network"}, RiskLevel: "caution"},
	{Name: "web-research", Version: "1.0.0", Description: "Structured web search and page content extraction for research tasks", Author: "Robot Accomplice AG", Tier: "official", Permissions: []string{"network"}, RiskLevel: "safe"},
}

type catalogApp struct {
	Name             string
	Version          string
	Description      string
	Author           string
	AgentName        string
	Tier             string
	MinModelParams   string
	RecommendedModel string
	SkillsCount      int
	SubagentsCount   int
}

var fallbackAppCatalog = []catalogApp{
	{Name: "tabletop-gm", Version: "1.0.0", Description: "Collaborative storyteller for tabletop RPG sessions using the d20 system", Author: "Robot Accomplice AG", AgentName: "The Narrator", Tier: "official", MinModelParams: "32B", RecommendedModel: "ollama/qwen2.5:32b", SkillsCount: 13, SubagentsCount: 3},
	{Name: "eastern-philosophy", Version: "1.0.0", Description: "Contemplative philosophical dialogue grounded in Eastern traditions", Author: "Robot Accomplice AG", AgentName: "The Sage", Tier: "official", MinModelParams: "14B", RecommendedModel: "ollama/qwen2.5:32b", SkillsCount: 8, SubagentsCount: 2},
	{Name: "western-philosophy", Version: "1.0.0", Description: "Rigorous philosophical inquiry grounded in Western traditions", Author: "Robot Accomplice AG", AgentName: "The Philosopher", Tier: "official", MinModelParams: "14B", RecommendedModel: "ollama/qwen2.5:32b", SkillsCount: 8, SubagentsCount: 2},
}
