package models

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/daemoncontrol"
)

var circuitCmd = &cobra.Command{
	Use:   "circuit",
	Short: "Manage circuit breaker state for LLM providers",
}

var circuitStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show circuit breaker status for all providers",
	RunE: func(cmd *cobra.Command, args []string) error {
		client, err := circuitControlClient()
		if err != nil {
			return err
		}
		status, err := client.BreakerStatus(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.OutputResult(status, printBreakerStatus)
		return nil
	},
}

var circuitResetCmd = &cobra.Command{
	Use:   "reset [provider]",
	Short: "Reset the circuit breaker for a provider",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client, err := circuitControlClient()
		if err != nil {
			return err
		}
		result, err := client.ResetBreaker(commandContext(cmd), args[0])
		if err != nil {
			return err
		}
		cmdutil.OutputResult(result, func(any) {
			fmt.Printf("reset circuit breaker for %s\n", args[0])
		})
		return nil
	},
}

var circuitOpenCmd = &cobra.Command{
	Use:   "open [provider]",
	Short: "Quarantine a provider — force its breaker open to halt a runaway loop (operator kill-switch)",
	Long: "Force-open (quarantine) a provider's circuit breaker so the router stops " +
		"sending it traffic. Use this to surgically halt a runaway or flapping provider " +
		"loop without killing the daemon. It stays quarantined until you run " +
		"`roboticus circuit reset <provider>`.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		client, err := circuitControlClient()
		if err != nil {
			return err
		}
		result, err := client.ForceOpenBreaker(commandContext(cmd), args[0])
		if err != nil {
			return err
		}
		cmdutil.OutputResult(result, func(any) {
			fmt.Printf("quarantined provider %s (breaker forced open) — restore with `roboticus circuit reset %s`\n", args[0], args[0])
		})
		return nil
	},
}

func init() {
	circuitCmd.AddCommand(circuitStatusCmd, circuitResetCmd, circuitOpenCmd)
}

func circuitControlClient() (daemoncontrol.Client, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return daemoncontrol.Client{}, err
	}
	endpoint := strings.TrimSpace(viper.GetString("gateway.url"))
	if endpoint == "" {
		bind := strings.TrimSpace(cfg.Server.Bind)
		if bind == "" || bind == "0.0.0.0" || bind == "::" {
			bind = "127.0.0.1"
		}
		port := cfg.Server.Port
		if port == 0 {
			port = core.DefaultServerPort
		}
		endpoint = fmt.Sprintf("http://%s:%d", bind, port)
	}
	return daemoncontrol.Client{
		Endpoint: endpoint,
		Timeout:  10 * time.Second,
	}, nil
}

func printBreakerStatus(data any) {
	payload, ok := data.(map[string]any)
	if !ok {
		cmdutil.PrintJSON(data)
		return
	}
	// BreakerStatus serializes "breakers" as an array of provider status objects
	// (llm.ProviderStatus), not a map.
	breakers, ok := payload["breakers"].([]any)
	if !ok {
		cmdutil.PrintJSON(data)
		return
	}
	rows := make([][]string, 0, len(breakers))
	anyUnfunded := false
	for _, raw := range breakers {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		provider, _ := entry["name"].(string)
		health, _ := entry["health_state"].(string)
		if health == "" {
			health = "unknown"
		}
		funding := "ok"
		if tripped, _ := entry["credit_tripped"].(bool); tripped {
			anyUnfunded = true
			funding = "unfunded — paused"
			if probing, _ := entry["credit_probing"].(bool); probing {
				funding = "unfunded — retrying"
			}
		}
		rows = append(rows, []string{provider, health, funding})
	}
	cmdutil.OutputTable([]string{"provider", "health", "funding"}, rows)
	if anyUnfunded {
		fmt.Println("\nA provider is out of credits and has been paused; other models are handling requests. " +
			"Top up its account and roboticus retries it within ~1h, or run `roboticus circuit reset <provider>` to restore it immediately.")
	}
}

func commandContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}
