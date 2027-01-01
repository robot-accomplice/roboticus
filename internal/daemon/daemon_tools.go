package daemon

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agency"
	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/camera"
	"roboticus/internal/channel"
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

func newAgencyService(cfg *core.Config, store *db.Store, embedClient *llm.EmbeddingClient, vaultCache *vaultScanCache) *agency.Service {
	candidates := db.NewAgencyCandidateRepository(store)
	memoryProvider := agency.NewMemoryProvider(candidates)
	relationshipProvider := agency.NewRelationshipProvider(candidates)
	if embedClient != nil {
		emb := &agencyVaultEmbedder{ec: embedClient}
		memoryProvider.SetEmbedder(emb)
		relationshipProvider.SetSemanticContext(&proactiveOpenLoops{candidates: candidates}, emb)
	}
	providers := []agency.CandidateProvider{
		agency.NewCommitmentProvider(db.NewAgencyCommitmentRepository(store)),
		agency.NewSchedulerProvider(candidates),
		agency.NewTaskProvider(candidates),
		memoryProvider,
		relationshipProvider,
		agency.NewInspirationProvider(db.NewInspirationRepository(store), cfg.Memory.Inspiration.Settings().Candidates),
	}
	// Vault provider (proactive episodic recall, "your vault is my map"): wired only
	// when Obsidian is enabled, with the scanned vault as the lexical-search adapter
	// and the ProactiveMemory read as the open-loop source. The scope ("vault") is
	// off by default, so even when wired it stays dormant until the operator opts in.
	if cfg.Obsidian.Enabled && strings.TrimSpace(cfg.Obsidian.VaultPath) != "" {
		if vault := scanVaultBounded(vaultCache, cfg.Obsidian.VaultPath); vault != nil {
			vaultProvider := agency.NewVaultProvider(
				newObsidianVaultSearch(vault, cfg.Obsidian.VaultPath),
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
	}
	svc := agency.NewService(cfg.Agency, db.NewAgencyRepository(store), providers...)
	svc.SetBounds(db.NewAgencyBoundsRepository(store))
	return svc
}

// vaultScanCache memoizes the scanned Obsidian vault for the current vault path so that
// rebuilding the agency service (an agency-config-apply) reuses the existing scan instead of
// re-walking the filesystem. Without it, every reconfig re-runs the bounded scan, and on a
// wedged vault path each re-scan abandons another goroutine blocked on the un-cancelable open
// syscall — turning the documented one-per-boot residual into an unbounded per-reconfig leak.
// The in-flight guard caps it at one running scan per path, and the scan goroutine clears the
// guard on completion so a filesystem that recovers is re-scanned on the next rebuild.
type vaultScanCache struct {
	mu       sync.Mutex
	path     string               // the vault path the cached state describes
	vault    *agent.ObsidianVault // non-nil once a scan for path succeeded; reused on reconfig
	scanning bool                 // a scan for path is in-flight (possibly blocked on a wedged FS)
}

// scanVaultBounded returns a scanned vault for path, bounded so a misconfigured or wedged vault
// path can never hang the daemon or accumulate goroutines across reconfigs. It reuses a prior
// successful scan for the same path (no re-walk on reconfig), skips spawning when a scan for the
// path is already in-flight (the bounded residual), and otherwise runs the scan under
// vaultScanBootTimeout. On timeout the scan goroutine is abandoned — the blocking open syscall
// cannot be context-canceled (RCA 2026-06-26: prod hung opening `~/Desktop/My Vault`) — but it
// stays the single in-flight scan for the path and self-clears the guard if the filesystem
// recovers. Returns nil when no vault is available; the optional, off-by-default vault provider
// is simply not wired this cycle. A nil cache disables memoization (scan every call, e.g. tests).
func scanVaultBounded(cache *vaultScanCache, path string) *agent.ObsidianVault {
	if cache != nil {
		cache.mu.Lock()
		if cache.path != path { // path changed: drop stale state for the old path
			cache.path, cache.vault, cache.scanning = path, nil, false
		}
		switch {
		case cache.vault != nil:
			v := cache.vault
			cache.mu.Unlock()
			return v // reuse the prior successful scan; no re-walk on reconfig
		case cache.scanning:
			cache.mu.Unlock()
			log.Debug().Str("vault", path).
				Msg("vault scan already in-flight for this path; skipping a duplicate scan (bounds the wedged-path residual to one goroutine)")
			return nil
		}
		cache.scanning = true
		cache.mu.Unlock()
	}

	vault := agent.NewObsidianVault(agent.ObsidianConfig{VaultPath: path})
	scanDone := make(chan error, 1)
	go func() {
		err := vault.Scan()
		if cache != nil {
			cache.mu.Lock()
			if cache.path == path { // still the current path: publish the outcome
				cache.scanning = false
				if err == nil {
					cache.vault = vault
				}
			}
			cache.mu.Unlock()
		}
		scanDone <- err // buffered (cap 1): never blocks, even after the select moved on
	}()

	select {
	case err := <-scanDone:
		if err != nil {
			log.Warn().Err(err).Str("vault", vault.Root()).Msg("vault provider disabled: vault scan failed")
			return nil
		}
		return vault
	case <-time.After(vaultScanBootTimeout):
		// Abandon the scan: the blocking open syscall on a wedged FS cannot be context-canceled.
		// Instrumented (Rule 14) and bounded — `scanning` stays true so reconfigs skip
		// re-spawning, and the goroutine above clears it (caching a late success) if the path
		// recovers. So this is one in-flight scan per path, never a per-reconfig accumulation.
		log.Warn().Str("vault", vault.Root()).Dur("timeout", vaultScanBootTimeout).
			Msg("vault provider disabled: vault scan exceeded the timeout (inaccessible path / hung filesystem); scan goroutine abandoned on the un-cancelable open, will self-clear if the path recovers")
		return nil
	}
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
// obsidianVaultRescanInterval bounds how often the agency VaultProvider
// re-scans the Obsidian vault so notes created after daemon boot surface
// without requiring a config-change rebuild (KOP-42).
const obsidianVaultRescanInterval = 5 * time.Minute

type obsidianVaultSearch struct {
	mu             sync.Mutex
	vault          *agent.ObsidianVault
	vaultPath      string
	lastScanned    time.Time
	rescanInterval time.Duration
	now            func() time.Time
	rescan         func(path string) *agent.ObsidianVault
}

func newObsidianVaultSearch(vault *agent.ObsidianVault, vaultPath string) *obsidianVaultSearch {
	return &obsidianVaultSearch{
		vault:          vault,
		vaultPath:      strings.TrimSpace(vaultPath),
		lastScanned:    time.Now(),
		rescanInterval: obsidianVaultRescanInterval,
		now:            time.Now,
		rescan: func(path string) *agent.ObsidianVault {
			return scanVaultBounded(nil, path)
		},
	}
}

func (a *obsidianVaultSearch) SearchVault(query string, limit int) []agency.VaultNote {
	a.mu.Lock()
	nowFn := a.now
	if nowFn == nil {
		nowFn = time.Now
	}
	interval := a.rescanInterval
	if interval <= 0 {
		interval = obsidianVaultRescanInterval
	}
	shouldRescan := a.vaultPath != "" && a.rescan != nil && nowFn().Sub(a.lastScanned) >= interval
	path := a.vaultPath
	rescanFn := a.rescan
	if shouldRescan {
		// Advance timestamp before releasing lock so concurrent callers do not
		// trigger duplicate scans; if rescan fails we keep the last good vault.
		a.lastScanned = nowFn()
	}
	v := a.vault
	a.mu.Unlock()

	if shouldRescan {
		if fresh := rescanFn(path); fresh != nil {
			a.mu.Lock()
			a.vault = fresh
			v = fresh
			a.mu.Unlock()
		}
	}
	if v == nil {
		return nil
	}
	notes := v.SearchNotes(query, limit)
	out := make([]agency.VaultNote, 0, len(notes))
	for _, n := range notes {
		notePath := strings.TrimSpace(n.Path)
		if path != "" && notePath != "" && !filepath.IsAbs(notePath) {
			notePath = filepath.Join(path, notePath)
		}
		out = append(out, agency.VaultNote{Title: n.Title, Path: notePath})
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
		registerAvailableTool(tools, agenttools.NewHTTPFetchToolWithMaxBytes(cfg.EffectiveMaxFetchDownloadBytes()))
	}
	if cfg.GholaEnabled {
		registerAvailableTool(tools, agenttools.NewGholaTool(cfg.GholaPath))
	}
}

// buildCameraService constructs the runtime camera service the camera_capture tool
// wraps, reusing the shared provider construction (camera.NewConfiguredService, the
// same wiring the media CLI uses). It returns nil when camera capture is disabled or
// when the configured provider's backing executable is unavailable -- either way the
// tool is not advertised, so there is no capture path the model can reach. A missing
// provider is a fail-loud skip (logged), not a silent capture of a blank frame.
func buildCameraService(cfg core.CameraConfig) *camera.Service {
	if !cfg.Enabled {
		return nil
	}
	svc, err := camera.NewConfiguredService(camera.ConfigFromCore(cfg))
	if err != nil {
		log.Warn().Err(err).
			Msg("camera_capture disabled because the configured camera provider is unavailable")
		return nil
	}
	return svc
}

// registerCameraTool advertises camera_capture only when a runtime camera service is
// available. A nil service means no tool and therefore no capture path, which is how
// "on user direction only" is enforced structurally rather than by a guard the tool
// polices itself.
func registerCameraTool(registry *agent.ToolRegistry, svc *camera.Service) {
	if registry == nil || svc == nil {
		return
	}
	registry.Register(agenttools.NewCameraCaptureTool(svc))
}

// registerCameraWatchTools advertises start_visual_watch and stop_visual_watch
// only when the runtime camera service is enabled and available.
func registerCameraWatchTools(registry *agent.ToolRegistry, camCfg core.CameraConfig, svc *camera.Service, llmSvc *llm.Service, router *channel.Router) {
	if registry == nil || svc == nil || llmSvc == nil {
		return
	}
	eval := &camera.LLMFrameEvaluator{
		Completer: llmSvc,
		Model:     llmSvc.MaintenanceModel(),
	}
	mgr := camera.NewVisualWatchManager(svc, eval)
	mgr.SetDefaults(
		time.Duration(max(camCfg.WatchIntervalSeconds, 0))*time.Second,
		time.Duration(max(camCfg.WatchMaxDurationMinutes, 0))*time.Minute,
	)
	onNotify := func(sessionID, ch, recipient, watchID, note string) {
		if router == nil || strings.TrimSpace(ch) == "" || strings.TrimSpace(recipient) == "" {
			return
		}
		msg := fmt.Sprintf("Visual watch %s matched: %s", watchID, note)
		if err := router.SendReply(context.Background(), ch, recipient, msg); err != nil {
			log.Warn().Err(err).Str("watch_id", watchID).Str("channel", ch).Msg("visual watch notification failed")
		}
	}
	registry.Register(agenttools.NewStartVisualWatchTool(mgr, onNotify))
	registry.Register(agenttools.NewStopVisualWatchTool(mgr))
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
