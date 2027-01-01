package statusview

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/statsview"
	buildversion "roboticus/internal/version"
	"roboticus/internal/walletstate"
)

type Snapshot struct {
	AgentName   string
	AgentStatus string
	Version     string
	Model       string
	// ChatHostCtxSize is the RESOLVED effective context window (tokens) the bundled
	// llama.cpp chat sidecar launches with — the real --ctx-size after auto-derivation
	// from RAM, not the raw config value (0/"auto"). Zero when the bundled chat host is
	// disabled (a config-resolved provider is primary), so status hides the line then.
	// Populated by the cmd layer (statusview must not import daemon).
	ChatHostCtxSize int
	Uptime          string
	SessionsActive  int
	SkillsEnabled   int
	SkillsTotal     int
	CronJobs        int
	CronFailed      int
	CacheHitRatePct float64
	WalletBalance   float64
	WalletToken     string
	Embedding       llm.EmbeddingTier
	Providers       []ProviderStatus
	Channels        []ChannelStatus
}

type ProviderStatus struct {
	Name   string
	State  string
	Format string
	Tier   string
}

type ChannelStatus struct {
	Platform string
	Status   string
}

func BuildSnapshot(ctx context.Context, store *db.Store, cfg *core.Config) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// BuildEmbedder probes a local embedder's reachability so the CLI status is
	// honest about a down Ollama instead of reporting a tier it can't deliver.
	// The probe is bounded so `roboticus status` never hangs; the client is
	// discarded — only the resolved tier is reported here.
	_, embedTier := llm.BuildEmbedder(ctx, cfg, 2*time.Second)
	snap := Snapshot{
		AgentName:   "unknown",
		AgentStatus: "unknown",
		Version:     buildversion.Version,
		Model:       "auto",
		Uptime:      "unknown",
		WalletToken: walletstate.DefaultCurrency,
		Embedding:   embedTier,
	}
	if cfg != nil {
		if cfg.Agent.Name != "" {
			snap.AgentName = cfg.Agent.Name
		}
		if cfg.Models.Primary != "" {
			snap.Model = cfg.Models.Primary
			// When the primary routes to the bundled chat host, report the model the
			// sidecar is ACTUALLY serving (queried live), not just the configured
			// expectation — a sidecar reuses an already-provisioned GGUF across restarts,
			// so it can serve a different model than the config names. Falls back to the
			// configured value when the sidecar is unreachable (daemon down). The sidecar is
			// matched by endpoint, not name (KOP-418): an operator may declare it as
			// [providers.local-qwen], and the label keeps that operator name.
			if cfg.Models.LocalChatHost.Enable && llm.RouteServedByChatSidecar(cfg, cfg.Models.Primary) {
				port := llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)
				if actual, ok := llm.ProbeBundledChatModel(ctx, fmt.Sprintf("http://127.0.0.1:%d", port), 2*time.Second); ok {
					provider, _, _ := strings.Cut(strings.TrimSpace(cfg.Models.Primary), "/")
					snap.Model = provider + "/" + actual
				}
			}
		}
		snap.AgentStatus = "local_snapshot"
		snap.Providers = providerStatuses(cfg)
		snap.Channels = channelStatuses(cfg)
	}
	if store == nil {
		return snap, nil
	}
	rq := db.NewRouteQueries(store)
	if count, err := rq.CountActiveSessions(ctx); err == nil {
		snap.SessionsActive = count
	} else if !isMissingSchemaError(err) {
		return snap, err
	}
	enabled, total, err := skillCounts(ctx, rq)
	if err != nil {
		return snap, err
	}
	snap.SkillsEnabled = enabled
	snap.SkillsTotal = total
	cron, err := cronstate.ReadJobs(ctx, store)
	if err != nil {
		return snap, err
	}
	snap.CronJobs, snap.CronFailed = cronCounts(cron)
	cache, err := statsview.ReadCacheStats(ctx, store)
	if err != nil {
		return snap, err
	}
	if hitRate, ok := cache["hit_rate"].(float64); ok {
		snap.CacheHitRatePct = hitRate * 100
	}
	balance, err := walletstate.ReadBalance(ctx, store)
	if err != nil {
		return snap, err
	}
	snap.WalletBalance = balance.Balance
	if balance.Currency != "" {
		snap.WalletToken = balance.Currency
	}
	return snap, nil
}

// ReadAgentStatus returns the operator-facing daemon status projection shared
// by REST and websocket surfaces. The caller passes the live, post-probe
// embedding tier (the daemon's BuildEmbedder result); a zero-value tier means
// no live probe is available, so the configured tier is reported instead.
func ReadAgentStatus(llmSvc *llm.Service, cfg *core.Config, startedAt time.Time, tier llm.EmbeddingTier) map[string]any {
	providers := []llm.ProviderStatus{}
	chatRouteConfigured := false
	if llmSvc != nil {
		providers = llmSvc.Status()
		chatRouteConfigured = llmSvc.ChatRouteConfigured()
	}
	if tier.Mode == "" {
		tier = llm.ResolveEmbeddingTier(cfg)
	}
	name := ""
	id := ""
	primary := "auto"
	if cfg != nil {
		name = cfg.Agent.Name
		id = cfg.Agent.ID
		if cfg.Models.Primary != "" {
			primary = cfg.Models.Primary
		}
	}
	uptime := time.Since(startedAt)
	if startedAt.IsZero() {
		uptime = 0
	}
	return map[string]any{
		"state":                  "running",
		"name":                   name,
		"agent_name":             name,
		"agent_id":               id,
		"status":                 "ok",
		"uptime":                 uptime.String(),
		"uptime_seconds":         uptime.Seconds(),
		"version":                buildversion.Version,
		"primary_model":          primary,
		"active_model":           primary,
		"primary_provider_state": "closed",
		"cache_entries":          0,
		"cache_hit_rate_pct":     0.0,
		"providers":              providers,
		// True when a configured chat route can authenticate; see llm.Service.ChatRouteConfigured.
		"chat_route_configured": chatRouteConfigured,
		"embedding":             tier,
		// Which embedder backend the config selects (bundled sidecar vs a
		// config-resolved provider) — so status shows whether the bundled
		// embedder is the active engine, distinct from the live tier/mode.
		"embedding_engine": string(llm.EffectiveEmbeddingEngine(cfg)),
	}
}

func providerStatuses(cfg *core.Config) []ProviderStatus {
	if len(cfg.Providers) == 0 {
		return nil
	}
	providers := make([]ProviderStatus, 0, len(cfg.Providers))
	for name, provider := range cfg.Providers {
		providers = append(providers, ProviderStatus{
			Name:   name,
			State:  "unknown_local_config_only",
			Format: provider.Format,
			Tier:   provider.Tier,
		})
	}
	return providers
}

func channelStatuses(cfg *core.Config) []ChannelStatus {
	var channels []ChannelStatus
	add := func(name string, configured bool, enabled bool) {
		if !configured {
			return
		}
		status := "configured_disabled"
		if enabled {
			status = "configured_enabled"
		}
		channels = append(channels, ChannelStatus{Platform: name, Status: status})
	}
	add("telegram", cfg.Channels.Telegram != nil, cfg.Channels.Telegram != nil && cfg.Channels.Telegram.Enabled)
	add("whatsapp", cfg.Channels.WhatsApp != nil, cfg.Channels.WhatsApp != nil && cfg.Channels.WhatsApp.Enabled)
	add("discord", cfg.Channels.Discord != nil, cfg.Channels.Discord != nil && cfg.Channels.Discord.Enabled)
	add("slack", cfg.Channels.Slack != nil, cfg.Channels.Slack != nil && cfg.Channels.Slack.Enabled)
	add("signal", cfg.Channels.Signal != nil, cfg.Channels.Signal != nil && cfg.Channels.Signal.Enabled)
	add("email", cfg.Channels.Email != nil, cfg.Channels.Email != nil && cfg.Channels.Email.Enabled)
	add("voice", cfg.Channels.Voice != nil, cfg.Channels.Voice != nil && cfg.Channels.Voice.Enabled)
	return channels
}

func skillCounts(ctx context.Context, rq *db.RouteQueries) (enabled int, total int, err error) {
	rows, err := rq.ListSkillsFull(ctx)
	if err != nil {
		if isMissingSchemaError(err) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, name, kind, riskLevel, createdAt, version, sourcePath string
		var description *string
		var usageCount int64
		var lastUsed sql.NullString
		var isEnabled bool
		if err := rows.Scan(&id, &name, &kind, &description, &isEnabled, &version, &riskLevel, &createdAt, &usageCount, &lastUsed, &sourcePath); err != nil {
			return 0, 0, err
		}
		total++
		if isEnabled {
			enabled++
		}
	}
	return enabled, total, rows.Err()
}

func cronCounts(data map[string]any) (total int, failed int) {
	jobs, _ := data["jobs"].([]any)
	for _, job := range jobs {
		total++
		jm, _ := job.(map[string]any)
		if status, _ := jm["last_status"].(string); strings.EqualFold(status, "failed") {
			failed++
			continue
		}
		if errText, _ := jm["last_error"].(string); strings.TrimSpace(errText) != "" {
			failed++
		}
	}
	return total, failed
}

func isMissingSchemaError(err error) bool {
	return db.IsMissingRelation(err)
}
