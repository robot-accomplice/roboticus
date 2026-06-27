package daemon

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/plugin"
	"roboticus/internal/pluginstate"
)

// vaultScanBootTimeout bounds the synchronous Obsidian vault scan at boot so a
// misconfigured or inaccessible vault path cannot hang the daemon. Generous enough for a
// real vault scan; any finite bound saves the boot. A var (not const) so a test can shorten it.
var vaultScanBootTimeout = 15 * time.Second

func newAgencyService(cfg *core.Config, store *db.Store, embedClient *llm.EmbeddingClient) *agency.Service {
	candidates := db.NewAgencyCandidateRepository(store)
	providers := []agency.CandidateProvider{
		agency.NewSchedulerProvider(candidates),
		agency.NewTaskProvider(candidates),
		agency.NewMemoryProvider(candidates),
		agency.NewRelationshipProvider(candidates),
	}
	// Vault provider (proactive episodic recall, "your vault is my map"): wired only
	// when Obsidian is enabled, with the scanned vault as the lexical-search adapter
	// and the ProactiveMemory read as the open-loop source. The scope ("vault") is
	// off by default, so even when wired it stays dormant until the operator opts in.
	if cfg.Obsidian.Enabled && strings.TrimSpace(cfg.Obsidian.VaultPath) != "" {
		vault := agent.NewObsidianVault(agent.ObsidianConfig{VaultPath: cfg.Obsidian.VaultPath})
		// BOUND the vault scan: it filepath.Walk's the configured path, and a path on a
		// TCC-gated / iCloud / hung filesystem (e.g. ~/Desktop for a launchd daemon) blocks in
		// os.OpenFile indefinitely, hanging the ENTIRE daemon boot at the support phase (RCA
		// 2026-06-26: prod hung opening `/Users/.../Desktop/My Vault`). A misconfigured or
		// inaccessible vault path must NEVER brick the boot, so the OPTIONAL (off-by-default)
		// vault provider is skipped if the scan exceeds the timeout. The scan goroutine may stay
		// blocked on the un-cancelable open syscall (a blocking syscall cannot be context-canceled),
		// but it no longer holds the boot — a bounded one-per-boot leak only on a broken vault path.
		scanDone := make(chan error, 1)
		go func() { scanDone <- vault.Scan() }()
		select {
		case err := <-scanDone:
			if err != nil {
				log.Warn().Err(err).Str("vault", vault.Root()).Msg("vault provider disabled: vault scan failed")
			} else {
				vaultProvider := agency.NewVaultProvider(
					&obsidianVaultSearch{vault: vault},
					&proactiveOpenLoops{candidates: candidates},
				)
				// Upgrade open-loop↔note matching from lexical to embedding-semantic
				// relevance when the embedding client is wired (mirrors the skills
				// relevance gate). A nil client leaves the provider lexical-only.
				if embedClient != nil {
					vaultProvider.SetEmbedder(&agencyVaultEmbedder{ec: embedClient})
				}
				providers = append(providers, vaultProvider)
			}
		case <-time.After(vaultScanBootTimeout):
			log.Warn().Str("vault", vault.Root()).Dur("timeout", vaultScanBootTimeout).
				Msg("vault provider disabled: vault scan exceeded the boot timeout (inaccessible path / hung filesystem); the daemon must not hang on it")
		}
	}
	return agency.NewService(cfg.Agency, db.NewAgencyRepository(store), providers...)
}

// agencyVaultEmbedder adapts *llm.EmbeddingClient to agency.agencyEmbedder so the
// agency package can rank open-loop↔note relevance semantically without importing
// internal/llm (which would risk an import cycle). It embeds with
// TaskClassification — the same task the skills relevance gate and the guard
// semantic classifier use — so the loop↔note comparison is symmetric and
// in-distribution for the pinned, task-prefixed embedder.
type agencyVaultEmbedder struct {
	ec *llm.EmbeddingClient
}

func (e *agencyVaultEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	return e.ec.EmbedSingle(ctx, text, llm.TaskClassification)
}

// obsidianVaultSearch adapts *agent.ObsidianVault to agency.vaultSearch so the
// agency package relates open loops to vault notes without importing internal/agent
// (avoiding the agency→agent import cycle). It maps the agent note type to the
// stdlib-typed agency.VaultNote the port declares.
type obsidianVaultSearch struct {
	vault *agent.ObsidianVault
}

func (a *obsidianVaultSearch) SearchVault(query string, limit int) []agency.VaultNote {
	notes := a.vault.SearchNotes(query, limit)
	out := make([]agency.VaultNote, 0, len(notes))
	for _, n := range notes {
		out = append(out, agency.VaultNote{Title: n.Title, Path: n.Path})
	}
	return out
}

// proactiveOpenLoops adapts the agency candidate repository's ProactiveMemory read
// to agency.openLoopSource: the vault provider's open loops are exactly the recent,
// signal-bearing executive working-memory entries the memory provider already uses.
type proactiveOpenLoops struct {
	candidates *db.AgencyCandidateRepository
}

func (a *proactiveOpenLoops) OpenLoops(ctx context.Context) ([]core.AgencyMemoryRow, error) {
	return a.candidates.ProactiveMemory(ctx)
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
