package daemon

import (
	"net/url"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/plugin"
	"roboticus/internal/pluginstate"
)

func newAgencyService(cfg core.AgencyConfig, store *db.Store) *agency.Service {
	candidates := db.NewAgencyCandidateRepository(store)
	return agency.NewService(
		cfg,
		db.NewAgencyRepository(store),
		agency.NewSchedulerProvider(candidates),
		agency.NewTaskProvider(candidates),
		agency.NewMemoryProvider(candidates),
		agency.NewRelationshipProvider(candidates),
	)
}

func registerWebTools(tools *agent.ToolRegistry, cfg core.WebToolsConfig) {
	if tools == nil {
		return
	}
	if cfg.WebSearchEnabled {
		searchURL := strings.TrimSpace(cfg.WebSearchURL)
		if !validWebSearchURL(searchURL) {
			log.Warn().
				Str("configured_url", cfg.WebSearchURL).
				Msg("web_search disabled because no valid search API/gateway is configured")
		} else if consumerSearchPageURL(searchURL) {
			log.Warn().
				Str("configured_url", cfg.WebSearchURL).
				Msg("web_search disabled because consumer search pages are not supported search APIs")
		} else {
			registerAvailableTool(tools, agenttools.NewWebSearchTool(searchURL, cfg.WebSearchAPIKey))
		}
	}
	if cfg.HTTPFetchEnabled {
		registerAvailableTool(tools, agenttools.NewHTTPFetchTool())
	}
	if cfg.GholaEnabled {
		registerAvailableTool(tools, agenttools.NewGholaTool(cfg.GholaPath))
	}
}

func registerAvailableTool(registry *agent.ToolRegistry, tool agenttools.Tool) bool {
	if registry == nil || tool == nil {
		return false
	}
	if executableTool, ok := tool.(agenttools.ExecutableBackedTool); ok {
		resolved, err := executableTool.ResolveExecutable()
		if err != nil {
			log.Warn().
				Err(err).
				Str("tool", tool.Name()).
				Msg("executable-backed tool disabled because executable is unavailable")
			return false
		}
		tool = executableTool.WithResolvedExecutable(resolved)
	}
	registry.Register(tool)
	return true
}

func validWebSearchURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	return err == nil && parsed.Scheme != "" && parsed.Host != ""
}

func consumerSearchPageURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.ToLower(parsed.EscapedPath())
	if strings.Contains(host, "duckduckgo.com") && host != "api.duckduckgo.com" {
		return true
	}
	if (host == "google.com" || strings.HasSuffix(host, ".google.com")) && host != "www.googleapis.com" {
		return true
	}
	return strings.Contains(path, "/html")
}

func buildPluginRegistry(cfg *core.Config) (*plugin.Registry, error) {
	return pluginstate.BuildRegistry(cfg, true)
}
