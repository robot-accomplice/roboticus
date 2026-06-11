package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/agentstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"strings"

	"github.com/spf13/cobra"
)

var agentsCmd = &cobra.Command{
	Use:   "agents",
	Short: "Manage agents",
}

var agentsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all agents",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalAgentRegistry(commandContext(cmd))
		if err != nil {
			return err
		}
		agents, ok := data["agents"].([]map[string]any)
		if !ok {
			cmdutil.PrintJSON(data)
			return nil
		}
		if len(agents) == 0 {
			fmt.Println("No agents.")
			return nil
		}
		rows := make([][]string, 0, len(agents))
		for _, a := range agents {
			rows = append(rows, []string{
				fmt.Sprint(a["id"]),
				fmt.Sprint(a["status"]),
				fmt.Sprint(a["model"]),
			})
		}
		cmdutil.OutputTable([]string{"Agent", "Status", "Model"}, rows)
		return nil
	},
}

var agentsStartCmd = &cobra.Command{
	Use:   "start [id]",
	Short: "Start an agent",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return setLocalAgentEnabled(commandContext(cmd), args[0], true)
	},
}

var agentsStopCmd = &cobra.Command{
	Use:   "stop [id]",
	Short: "Stop an agent",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return setLocalAgentEnabled(commandContext(cmd), args[0], false)
	},
}

func init() {
	agentsCmd.AddCommand(agentsListCmd, agentsStartCmd, agentsStopCmd)
}

func readLocalAgentRegistry(ctx context.Context) (map[string]any, error) {
	store, cfg, closeStore, err := openAgentStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	agents, err := agentstate.BuildRegistryView(ctx, store, cfg)
	if err != nil {
		return nil, err
	}
	return map[string]any{"agents": agents}, nil
}

func setLocalAgentEnabled(ctx context.Context, idOrName string, enabled bool) error {
	store, _, closeStore, err := openAgentStore()
	if err != nil {
		return err
	}
	defer closeStore()
	return db.NewAgentsRepository(store).SetEnabledByNameOrID(ctx, idOrName, enabled)
}

func openAgentStore() (*db.Store, *core.Config, func(), error) {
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
	restoreLogLevel := suppressSessionInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return nil, nil, func() {}, fmt.Errorf("open agent registry database: %w", err)
	}
	return store, &cfg, func() { _ = store.Close() }, nil
}
