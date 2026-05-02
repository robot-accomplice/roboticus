package admin

import (
	"fmt"
	"sort"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"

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
		data, err := cmdutil.APIGet("/api/roster")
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
		data, err := cmdutil.APIGet("/api/subagents")
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var adminStatsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show cost, cache, and efficiency stats",
	RunE: func(cmd *cobra.Command, args []string) error {
		for _, endpoint := range []struct{ name, path string }{
			{"Costs", "/api/stats/costs"},
			{"Cache", "/api/stats/cache"},
			{"Efficiency", "/api/stats/efficiency"},
		} {
			data, err := cmdutil.APIGet(endpoint.path)
			if err != nil {
				fmt.Printf("%s: error (%v)\n", endpoint.name, err)
				continue
			}
			fmt.Printf("--- %s ---\n", endpoint.name)
			cmdutil.PrintJSON(data)
		}
		return nil
	},
}

func init() {
	adminCmd.AddCommand(
		adminRosterCmd, adminModelsCmd, adminSubagentsCmd, adminStatsCmd,
	)
}
