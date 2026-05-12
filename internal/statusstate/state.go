package statusstate

import (
	"context"
	"database/sql"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
	"roboticus/internal/statsstate"
	"roboticus/internal/walletstate"
)

type Snapshot struct {
	AgentName       string
	AgentStatus     string
	Model           string
	Uptime          string
	SessionsActive  int
	SkillsEnabled   int
	SkillsTotal     int
	CronJobs        int
	CronFailed      int
	CacheHitRatePct float64
	WalletBalance   float64
	WalletToken     string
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
	snap := Snapshot{
		AgentName:   "unknown",
		AgentStatus: "unknown",
		Model:       "auto",
		Uptime:      "unknown",
		WalletToken: walletstate.DefaultCurrency,
	}
	if cfg != nil {
		if cfg.Agent.Name != "" {
			snap.AgentName = cfg.Agent.Name
		}
		if cfg.Models.Primary != "" {
			snap.Model = cfg.Models.Primary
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
	cache, err := statsstate.ReadCacheStats(ctx, store)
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
		var id, name, kind, riskLevel, createdAt, version string
		var description *string
		var usageCount int64
		var lastUsed sql.NullString
		var isEnabled bool
		if err := rows.Scan(&id, &name, &kind, &description, &isEnabled, &version, &riskLevel, &createdAt, &usageCount, &lastUsed); err != nil {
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
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "no such column")
}
