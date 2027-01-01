// Code organization: part of package models, split from models.go by responsibility (~500-line cap).

package models

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func localRoutingDiagnostics(ctx context.Context, cfg core.Config) map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	// Best-effort: routing diagnostics/config-apply work with a nil store when no
	// state DB is present, so any open failure is ignored.
	store, closeStore, _ := cmdutil.OpenStoreFromConfig(cfg, false)
	defer closeStore()
	specs := make([]string, 0, 1+len(cfg.Models.Fallback))
	if strings.TrimSpace(cfg.Models.Primary) != "" {
		specs = append(specs, cfg.Models.Primary)
	}
	specs = append(specs, cfg.Models.Fallback...)
	policies := llm.EffectiveModelPolicies(ctx, store, cfg.Models.Policy)
	overrides := make(map[string]llm.RoleEligibility, len(cfg.Models.RoleEligibility))
	for model, eligibility := range cfg.Models.RoleEligibility {
		overrides[model] = llm.RoleEligibility{
			Orchestrator: eligibility.Orchestrator,
			Subagent:     eligibility.Subagent,
			Reason:       eligibility.Reason,
		}
	}
	persistedPolicies := []db.ModelPolicyRow{}
	if store != nil {
		persistedPolicies = db.ListModelPolicies(ctx, store)
	}
	return map[string]any{
		"config": map[string]any{
			"routing_mode":      cfg.Models.Routing.Mode,
			"primary":           cfg.Models.Primary,
			"fallbacks":         cfg.Models.Fallback,
			"policy":            cfg.Models.Policy,
			"persisted_policy":  persistedPolicies,
			"cost_aware":        cfg.Models.Routing.CostAware,
			"cost_weight":       cfg.Models.Routing.CostWeight,
			"role_eligibility":  cfg.Models.RoleEligibility,
			"effective_policy":  llm.EffectiveModelPolicy(specs, policies),
			"effective_targets": llm.EffectiveRoleEligibility(specs, overrides),
		},
	}
}

var modelsScanCmd = &cobra.Command{
	Use:   "scan [provider]",
	Short: "Scan providers for available models",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		directResults := map[string][]string{}

		providers := providerURLsFromCore(cfg)
		for name, url := range providers {
			if len(args) > 0 && !strings.EqualFold(name, args[0]) {
				continue
			}
			models := probeProvider(name, url)
			if len(models) > 0 {
				directResults[name] = models
			}
		}

		if len(directResults) > 0 {
			var allDiscovered []string
			var rows [][]string
			providerNames := make([]string, 0, len(directResults))
			for provider := range directResults {
				providerNames = append(providerNames, provider)
			}
			sort.Strings(providerNames)
			for _, provider := range providerNames {
				models := directResults[provider]
				sort.Strings(models)
				for _, m := range models {
					allDiscovered = append(allDiscovered, provider+"/"+m)
					rows = append(rows, []string{provider, m})
				}
			}
			_ = printBenchmarkSectionTitle(os.Stdout, "Discovered models")
			cmdutil.OutputTable([]string{"Provider", "Model"}, rows)
			fmt.Println()

			// Offer to add to config.
			fmt.Print("  Add discovered models to your config? [y/N] ")
			var input string
			if _, err := fmt.Scanln(&input); err != nil && err.Error() != "unexpected newline" {
				fmt.Fprintf(os.Stderr, "  (stdin read error: %v)\n", err)
			}
			if strings.ToLower(input) == "y" || strings.ToLower(input) == "yes" {
				// Set the first as primary, rest as fallbacks.
				if len(allDiscovered) > 0 {
					if _, err := applyModelChainConfig(cmd.Context(), cfg, allDiscovered[0], allDiscovered[1:]); err != nil {
						_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("update failed: %v", err))
					} else {
						_ = printBenchmarkField(os.Stdout, "Config", fmt.Sprintf("primary=%s, %d fallback(s)", allDiscovered[0], len(allDiscovered)-1))
					}
				}
			} else {
				fmt.Print("  Print TOML snippet instead? [Y/n] ")
				if _, err := fmt.Scanln(&input); err != nil && err.Error() != "unexpected newline" {
					fmt.Fprintf(os.Stderr, "  (stdin read error: %v)\n", err)
				}
				if input == "" || strings.ToLower(input) == "y" || strings.ToLower(input) == "yes" {
					fmt.Println("  [models]")
					if len(allDiscovered) > 0 {
						fmt.Printf("  primary = %q\n", allDiscovered[0])
					}
					if len(allDiscovered) > 1 {
						var fbs []string
						for _, m := range allDiscovered[1:] {
							fbs = append(fbs, fmt.Sprintf("%q", m))
						}
						fmt.Printf("  fallbacks = [%s]\n", strings.Join(fbs, ", "))
					}
					fmt.Println()
				}
			}
			return nil
		}

		fmt.Println("No models discovered from locally configured providers.")
		return nil
	},
}

func providerURLsFromCore(cfg core.Config) map[string]string {
	result := map[string]string{}
	for name, provider := range cfg.Providers {
		if strings.TrimSpace(provider.URL) == "" {
			continue
		}
		result[name] = strings.TrimRight(provider.URL, "/")
	}
	return result
}

func applyModelChainConfig(ctx context.Context, cfg core.Config, primary string, fallbacks []string) (string, error) {
	// Best-effort: routing diagnostics/config-apply work with a nil store when no
	// state DB is present, so any open failure is ignored.
	store, closeStore, _ := cmdutil.OpenStoreFromConfig(cfg, false)
	defer closeStore()
	// StoreExecer, not store: ApplyConfigPatch takes an INTERFACE, and a nil *db.Store assigned
	// straight to it stays non-nil, so the callee's `store != nil` audit guard would pass and
	// panic on the nil receiver. That is reachable -- this opens the store best-effort, and a
	// machine with no state.db gets exactly that nil.
	return core.ApplyConfigPatch(ctx, cmdutil.StoreExecer(store), map[string]any{
		"models": map[string]any{
			"primary":   primary,
			"fallbacks": fallbacks,
		},
	})
}

// probeProvider attempts to discover models by hitting the provider's model endpoint directly.
func probeProvider(name, baseURL string) []string {
	client := &http.Client{Timeout: 5 * time.Second}

	// Try Ollama-style endpoint first.
	if models := probeOllama(client, baseURL); len(models) > 0 {
		return models
	}

	// Try OpenAI-compatible endpoint.
	if models := probeOpenAI(client, baseURL); len(models) > 0 {
		return models
	}

	return nil
}

func probeOllama(client *http.Client, baseURL string) []string {
	resp, err := client.Get(baseURL + "/api/tags")
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}
	var data map[string]any
	if json.Unmarshal(body, &data) != nil {
		return nil
	}
	models, ok := data["models"].([]any)
	if !ok {
		return nil
	}
	var result []string
	for _, m := range models {
		mm, _ := m.(map[string]any)
		if name, ok := mm["name"].(string); ok {
			result = append(result, name)
		} else if name, ok := mm["model"].(string); ok {
			result = append(result, name)
		}
	}
	return result
}

func probeOpenAI(client *http.Client, baseURL string) []string {
	resp, err := client.Get(baseURL + "/v1/models")
	if err != nil {
		return nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}
	var data map[string]any
	if json.Unmarshal(body, &data) != nil {
		return nil
	}
	models, ok := data["data"].([]any)
	if !ok {
		return nil
	}
	var result []string
	for _, m := range models {
		mm, _ := m.(map[string]any)
		if id, ok := mm["id"].(string); ok {
			result = append(result, id)
		}
	}
	return result
}

// modelsExerciseCmd is the single consolidated exercise command,
// replacing the formerly separate `exercise` (single-model) and
// `baseline` (all-models) commands. They did the same thing — exercise
// models through the prompt matrix, score, aggregate — just differing
// in selector and output shape. The consolidation makes the CLI a thin
