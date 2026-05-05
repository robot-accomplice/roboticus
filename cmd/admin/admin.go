package admin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/agentstate"
	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/spf13/cobra"
)

var adminCmd = &cobra.Command{
	Use:   "admin",
	Short: "Administrative operations",
}

var adminRosterCmd = &cobra.Command{
	Use:   "roster",
	Short: "List all agents in the roster",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalAdminRoster(adminCommandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var adminModelsCmd = &cobra.Command{
	Use:   "models",
	Short: "List available models and providers",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(localAdminModelsInventory(cfg))
		return nil
	},
}

func localAdminModelsInventory(cfg core.Config) map[string]any {
	type providerRow struct {
		Name        string `json:"name"`
		State       string `json:"state"`
		Format      string `json:"format"`
		IsLocal     bool   `json:"is_local"`
		HealthState string `json:"health_state"`
		Evidence    string `json:"evidence"`
		Reason      string `json:"reason,omitempty"`
		URL         string `json:"url,omitempty"`
	}

	providerNames := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		providerNames = append(providerNames, name)
	}
	sort.Strings(providerNames)

	providers := make([]providerRow, 0, len(providerNames))
	for _, name := range providerNames {
		provider := cfg.Providers[name]
		providers = append(providers, providerRow{
			Name:        name,
			State:       "unknown",
			Format:      strings.TrimSpace(provider.Format),
			IsLocal:     provider.IsLocal,
			HealthState: "unknown",
			Evidence:    "local_config_only",
			Reason:      "daemon breaker state is not available from local config",
			URL:         strings.TrimSpace(provider.URL),
		})
	}

	routingModels := make([]string, 0, 1+len(cfg.Models.Fallback))
	if primary := strings.TrimSpace(cfg.Models.Primary); primary != "" {
		routingModels = append(routingModels, primary)
	}
	for _, fallback := range cfg.Models.Fallback {
		if fallback = strings.TrimSpace(fallback); fallback != "" {
			routingModels = append(routingModels, fallback)
		}
	}

	return map[string]any{
		"models": providers,
		"routing": map[string]any{
			"mode":      cfg.Models.Routing.Mode,
			"primary":   cfg.Models.Primary,
			"fallbacks": cfg.Models.Fallback,
			"chain":     routingModels,
		},
		"evidence": "local_config_only",
		"note":     "live provider breaker health requires a daemon-control surface; local CLI inventory does not call the external models API",
	}
}

var adminSubagentsCmd = &cobra.Command{
	Use:   "subagents",
	Short: "List registered sub-agents",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalAdminSubagents(adminCommandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

func readLocalAdminRoster(ctx context.Context) (map[string]any, error) {
	store, cfg, closeStore, err := openAdminAgentStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	agents, err := agentstate.BuildRegistryView(ctx, store, cfg)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"agents":   agents,
		"roster":   agents,
		"count":    len(agents),
		"evidence": "local_agent_registry",
	}, nil
}

func readLocalAdminSubagents(ctx context.Context) (map[string]any, error) {
	store, cfg, closeStore, err := openAdminAgentStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	supervisor := "orchestrator"
	if cfg != nil && strings.TrimSpace(cfg.Agent.Name) != "" {
		supervisor = cfg.Agent.Name
	}
	agents, err := agentstate.BuildSubagentRegistryView(ctx, store, supervisor)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"agents":   agents,
		"count":    len(agents),
		"evidence": "local_agent_registry",
	}, nil
}

func openAdminAgentStore() (*db.Store, *core.Config, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, nil, func() {}, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		return nil, nil, func() {}, fmt.Errorf("database path is not configured")
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, func() {}, fmt.Errorf("agent registry database not found at %s", dbPath)
		}
		return nil, nil, func() {}, fmt.Errorf("read agent registry database: %w", err)
	}
	restoreLogLevel := suppressStatsInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return nil, nil, func() {}, fmt.Errorf("open agent registry database: %w", err)
	}
	return store, &cfg, func() { _ = store.Close() }, nil
}

var adminStatsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show cost, cache, and efficiency stats",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := adminCommandContext(cmd)
		for _, section := range []struct {
			name string
			read func() (map[string]any, error)
		}{
			{"Costs", func() (map[string]any, error) { return readLocalCosts(ctx, 500) }},
			{"Cache", func() (map[string]any, error) { return readLocalCacheStats(ctx) }},
			{"Efficiency", func() (map[string]any, error) { return readLocalEfficiency(ctx, "24h") }},
		} {
			data, err := section.read()
			if err != nil {
				fmt.Printf("%s: error (%v)\n", section.name, err)
				continue
			}
			fmt.Printf("--- %s ---\n", section.name)
			cmdutil.PrintJSON(data)
		}
		return nil
	},
}

func adminCommandContext(cmd *cobra.Command) context.Context {
	if cmd == nil {
		return context.Background()
	}
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

func init() {
	adminCmd.AddCommand(
		adminRosterCmd, adminModelsCmd, adminSubagentsCmd, adminStatsCmd,
	)
}
