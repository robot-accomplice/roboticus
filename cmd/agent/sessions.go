package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/db"
	"roboticus/internal/sessionstate"
	"strings"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
)

var sessionsCmd = &cobra.Command{
	Use:   "sessions",
	Short: "Manage agent sessions",
}

var sessionsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all sessions",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalSessions(commandContext(cmd), 100)
		if err != nil {
			return err
		}
		sessions, _ := data["sessions"].([]any)
		if len(sessions) == 0 {
			cmdutil.OutputMessage("No sessions.")
			return nil
		}
		cmdutil.OutputResult(data, func(d any) {
			rows := make([][]string, 0, len(sessions))
			for _, s := range sessions {
				sm, _ := s.(map[string]any)
				rows = append(rows, []string{
					fmt.Sprint(sm["id"]),
					fmt.Sprint(sm["agent_id"]),
					fmt.Sprint(sm["scope_key"]),
					fmt.Sprint(sm["nickname"]),
				})
			}
			cmdutil.OutputTable([]string{"Session", "Agent", "Scope", "Nickname"}, rows)
		})
		return nil
	},
}

var sessionsShowCmd = &cobra.Command{
	Use:   "show [id]",
	Short: "Show session details and messages",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalSession(commandContext(cmd), args[0])
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)

		msgs, err := readLocalSessionMessages(commandContext(cmd), args[0], 200)
		if err == nil {
			if messages, ok := msgs["messages"].([]any); ok {
				fmt.Printf("\n--- %d messages ---\n", len(messages))
				for _, m := range messages {
					mm, _ := m.(map[string]any)
					fmt.Printf("[%v] %v\n", mm["role"], truncateStr(fmt.Sprintf("%v", mm["content"]), 120))
				}
			}
		}
		return nil
	},
}

var sessionsDeleteCmd = &cobra.Command{
	Use:   "delete [id]",
	Short: "Delete a session",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := deleteLocalSession(commandContext(cmd), args[0]); err != nil {
			return err
		}
		fmt.Println("Session deleted.")
		return nil
	},
}

func truncateStr(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

var sessionsExportCmd = &cobra.Command{
	Use:   "export [id]",
	Short: "Export session messages as JSON or Markdown",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		format, _ := cmd.Flags().GetString("format")
		sessionID := args[0]

		msgs, err := readLocalSessionMessages(commandContext(cmd), sessionID, 200)
		if err != nil {
			return err
		}

		if format == "markdown" {
			return exportMarkdown(sessionID, msgs)
		}
		cmdutil.PrintJSON(msgs)
		return nil
	},
}

func exportMarkdown(sessionID string, data map[string]any) error {
	fmt.Printf("# Session %s\n\n", sessionID)
	messages, ok := data["messages"].([]any)
	if !ok {
		fmt.Println("No messages.")
		return nil
	}
	for _, m := range messages {
		mm, _ := m.(map[string]any)
		role, _ := mm["role"].(string)
		content := fmt.Sprintf("%v", mm["content"])
		fmt.Printf("## %s\n\n%s\n\n", role, content)
	}
	return nil
}

var sessionsCreateCmd = &cobra.Command{
	Use:   "create [agent-id]",
	Short: "Create a new session for an agent",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := createLocalSession(commandContext(cmd), args[0], "api")
		if err != nil {
			return err
		}
		fmt.Printf("Session created: %v\n", data["id"])
		return nil
	},
}

var sessionsBackfillNicknamesCmd = &cobra.Command{
	Use:   "backfill-nicknames",
	Short: "Generate nicknames for sessions that lack them",
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := backfillLocalSessionNicknames(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(result)
		return nil
	},
}

func init() {
	sessionsExportCmd.Flags().String("format", "json", "output format (json/markdown)")
	sessionsCmd.AddCommand(sessionsListCmd, sessionsShowCmd, sessionsDeleteCmd, sessionsExportCmd,
		sessionsCreateCmd, sessionsBackfillNicknamesCmd)
}

func readLocalSessions(ctx context.Context, limit int) (map[string]any, error) {
	store, closeStore, err := openSessionStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return sessionstate.ReadSessions(ctx, store, limit)
}

func readLocalSession(ctx context.Context, id string) (map[string]any, error) {
	store, closeStore, err := openSessionStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return sessionstate.ReadSession(ctx, store, id)
}

func readLocalSessionMessages(ctx context.Context, id string, limit int) (map[string]any, error) {
	store, closeStore, err := openSessionStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return sessionstate.ReadMessages(ctx, store, id, limit)
}

func createLocalSession(ctx context.Context, agentID, scopeKey string) (map[string]any, error) {
	store, closeStore, err := openSessionStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return sessionstate.CreateSession(ctx, store, agentID, scopeKey)
}

func deleteLocalSession(ctx context.Context, id string) error {
	store, closeStore, err := openSessionStore()
	if err != nil {
		return err
	}
	defer closeStore()
	return sessionstate.DeleteSession(ctx, store, id)
}

func backfillLocalSessionNicknames(ctx context.Context) (sessionstate.NicknameBackfillResult, error) {
	store, closeStore, err := openSessionStore()
	if err != nil {
		return sessionstate.NicknameBackfillResult{}, err
	}
	defer closeStore()
	return sessionstate.BackfillNicknames(ctx, store)
}

func openSessionStore() (*db.Store, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		return nil, func() {}, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, func() {}, nil
		}
		return nil, func() {}, fmt.Errorf("read sessions database: %w", err)
	}
	restoreLogLevel := suppressSessionInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return nil, func() {}, fmt.Errorf("open sessions database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

func suppressSessionInfoLogs() func() {
	previous := zerolog.GlobalLevel()
	if previous <= zerolog.InfoLevel {
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
		return func() { zerolog.SetGlobalLevel(previous) }
	}
	return func() {}
}
