package schedule

import (
	"context"
	"errors"
	"fmt"
	"os"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/cronstate"
	"roboticus/internal/db"
	"strings"

	"github.com/rs/zerolog"
	"github.com/spf13/cobra"
)

var cronCmd = &cobra.Command{
	Use:   "cron",
	Short: "Manage cron jobs",
}

var cronListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all cron jobs",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalCronJobs(commandContext(cmd))
		if err != nil {
			return err
		}
		jobs, ok := data["jobs"].([]any)
		if !ok || len(jobs) == 0 {
			fmt.Println("No scheduled jobs.")
			return nil
		}

		rows := make([][]string, 0, len(jobs))
		for _, j := range jobs {
			jm, _ := j.(map[string]any)
			name, _ := jm["name"].(string)
			enabled, _ := jm["enabled"].(bool)
			expr, _ := jm["schedule_expr"].(string)
			lastRun, _ := jm["last_run_at"].(string)
			nextRun, _ := jm["next_run_at"].(string)
			lastErr, _ := jm["last_error"].(string)

			status := "enabled"
			if !enabled {
				status = "paused"
			}
			if lastErr != "" {
				status = "error"
			}

			if lastRun == "" {
				lastRun = "never"
			}
			if nextRun == "" {
				nextRun = core.CLIMissingMark
			}

			// Truncate timestamps.
			if len(lastRun) > 19 {
				lastRun = lastRun[:19]
			}
			if len(nextRun) > 19 {
				nextRun = nextRun[:19]
			}

			rows = append(rows, []string{status, name, expr, lastRun, nextRun})
			if lastErr != "" {
				rows = append(rows, []string{"", "", "", "", "error: " + lastErr})
			}
		}
		cmdutil.OutputTable([]string{"Status", "Name", "Schedule", "Last Run", "Next Run"}, rows)
		return nil
	},
}

var cronCreateCmd = &cobra.Command{
	Use:   "create [name] [cron-expr]",
	Short: "Create a cron job",
	Args:  cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := createLocalCronJob(commandContext(cmd), args[0], args[1])
		if err != nil {
			return err
		}
		fmt.Printf("Created cron job: %v\n", data["id"])
		return nil
	},
}

var cronDeleteCmd = &cobra.Command{
	Use:   "delete [id]",
	Short: "Delete a cron job",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := deleteLocalCronJob(commandContext(cmd), args[0]); err != nil {
			return err
		}
		fmt.Println("Cron job deleted.")
		return nil
	},
}

// resolveJobID resolves a job argument to a UUID. If the argument contains
// a dash it is assumed to be a UUID already; otherwise it is treated as a
// job name and resolved from the local scheduler projection.
func resolveJobID(ctx context.Context, arg string) (string, error) {
	if strings.Contains(arg, "-") {
		return arg, nil
	}
	data, err := readLocalCronJobs(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to list jobs for name resolution: %w", err)
	}
	jobs, _ := data["jobs"].([]any)
	for _, j := range jobs {
		jm, _ := j.(map[string]any)
		if name, _ := jm["name"].(string); name == arg {
			if id, _ := jm["id"].(string); id != "" {
				return id, nil
			}
		}
	}
	return "", fmt.Errorf("no cron job found with name %q", arg)
}

var cronRunCmd = &cobra.Command{
	Use:   "run [id-or-name]",
	Short: "Trigger a cron job immediately (accepts UUID or job name)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := queueLocalCronJobNow(commandContext(cmd), args[0])
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var cronHistoryCmd = &cobra.Command{
	Use:   "history",
	Short: "Show recent cron run history",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := readLocalCronRuns(commandContext(cmd), 50)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var cronRecoverCmd = &cobra.Command{
	Use:   "recover",
	Short: "Recover paused or failed cron jobs",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := recoverLocalCronJobs(commandContext(cmd))
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var cronAuditDeliveryCmd = &cobra.Command{
	Use:   "audit-delivery",
	Short: "List cron jobs with invalid push-delivery targets",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := auditLocalCronDelivery(commandContext(cmd))
		if err != nil {
			return err
		}
		jobs, _ := data["jobs"].([]any)
		if len(jobs) == 0 {
			fmt.Println("No undeliverable push cron jobs.")
			return nil
		}
		rows := make([][]string, 0, len(jobs))
		for _, row := range jobs {
			job, _ := row.(map[string]any)
			rows = append(rows, []string{
				fmt.Sprint(job["id"]),
				fmt.Sprint(job["name"]),
				fmt.Sprint(job["delivery_mode"]),
				fmt.Sprint(job["delivery_channel"]),
				fmt.Sprint(job["delivery_recipient"]),
				fmt.Sprint(job["issue"]),
			})
		}
		cmdutil.OutputTable([]string{"ID", "Name", "Mode", "Channel", "Recipient", "Issue"}, rows)
		return nil
	},
}

var cronRepairDeliveryChannel string
var cronRepairDeliveryRecipient string
var cronRepairDeliveryDisable bool

var cronRepairDeliveryCmd = &cobra.Command{
	Use:   "repair-delivery [id-or-name]",
	Short: "Repair a cron job's delivery target",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := resolveJobID(commandContext(cmd), args[0])
		if err != nil {
			return err
		}
		mode := "push"
		if cronRepairDeliveryDisable {
			mode = "none"
		}
		data, err := repairLocalCronDelivery(commandContext(cmd), id, mode, cronRepairDeliveryChannel, cronRepairDeliveryRecipient)
		if err != nil {
			return err
		}
		cmdutil.PrintJSON(data)
		return nil
	},
}

var scheduleCmd = &cobra.Command{
	Use:   "schedule",
	Short: "Manage scheduled jobs (alias for cron)",
}

func init() {
	cronRepairDeliveryCmd.Flags().StringVar(&cronRepairDeliveryChannel, "channel", "", "Outbound delivery channel for push delivery")
	cronRepairDeliveryCmd.Flags().StringVar(&cronRepairDeliveryRecipient, "recipient", "", "Outbound delivery recipient/chat/room target for push delivery")
	cronRepairDeliveryCmd.Flags().BoolVar(&cronRepairDeliveryDisable, "disable-push", false, "Disable push delivery for the job instead of assigning a target")
	cronCmd.AddCommand(cronListCmd, cronCreateCmd, cronDeleteCmd, cronRunCmd, cronHistoryCmd, cronRecoverCmd, cronAuditDeliveryCmd, cronRepairDeliveryCmd)

	scheduleRepairDeliveryCmd := &cobra.Command{
		Use:   "repair-delivery [id-or-name]",
		Short: "Repair a scheduled job's delivery target",
		Args:  cobra.ExactArgs(1),
		RunE:  cronRepairDeliveryCmd.RunE,
	}
	scheduleRepairDeliveryCmd.Flags().StringVar(&cronRepairDeliveryChannel, "channel", "", "Outbound delivery channel for push delivery")
	scheduleRepairDeliveryCmd.Flags().StringVar(&cronRepairDeliveryRecipient, "recipient", "", "Outbound delivery recipient/chat/room target for push delivery")
	scheduleRepairDeliveryCmd.Flags().BoolVar(&cronRepairDeliveryDisable, "disable-push", false, "Disable push delivery for the job instead of assigning a target")
	// Register schedule as an alias command with duplicated subcommands.
	scheduleCmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "List all scheduled jobs",
			RunE:  cronListCmd.RunE,
		},
		&cobra.Command{
			Use:   "create [name] [cron-expr]",
			Short: "Create a scheduled job",
			Args:  cobra.ExactArgs(2),
			RunE:  cronCreateCmd.RunE,
		},
		&cobra.Command{
			Use:   "delete [id]",
			Short: "Delete a scheduled job",
			Args:  cobra.ExactArgs(1),
			RunE:  cronDeleteCmd.RunE,
		},
		&cobra.Command{
			Use:   "run [id-or-name]",
			Short: "Trigger a scheduled job immediately (accepts UUID or job name)",
			Args:  cobra.ExactArgs(1),
			RunE:  cronRunCmd.RunE,
		},
		&cobra.Command{
			Use:   "history",
			Short: "Show recent scheduled job run history",
			RunE:  cronHistoryCmd.RunE,
		},
		&cobra.Command{
			Use:   "recover",
			Short: "Recover paused or failed scheduled jobs",
			RunE:  cronRecoverCmd.RunE,
		},
		&cobra.Command{
			Use:   "audit-delivery",
			Short: "List scheduled jobs with invalid push-delivery targets",
			RunE:  cronAuditDeliveryCmd.RunE,
		},
		scheduleRepairDeliveryCmd,
	)
}

func readLocalCronJobs(ctx context.Context) (map[string]any, error) {
	store, closeStore, err := openCronStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return cronstate.ReadJobs(ctx, store)
}

func readLocalCronRuns(ctx context.Context, limit int) (map[string]any, error) {
	store, closeStore, err := openCronStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return cronstate.ReadRuns(ctx, store, limit)
}

func createLocalCronJob(ctx context.Context, name, expr string) (map[string]any, error) {
	store, closeStore, err := openCronStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return cronstate.CreateJob(ctx, store, name, expr)
}

func deleteLocalCronJob(ctx context.Context, id string) error {
	store, closeStore, err := openCronStore()
	if err != nil {
		return err
	}
	defer closeStore()
	return cronstate.DeleteJob(ctx, store, id)
}

func queueLocalCronJobNow(ctx context.Context, idOrName string) (map[string]any, error) {
	store, closeStore, err := openCronStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return cronstate.QueueJobNow(ctx, store, idOrName)
}

func recoverLocalCronJobs(ctx context.Context) (map[string]any, error) {
	store, closeStore, err := openCronStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return cronstate.RecoverJobs(ctx, store)
}

func auditLocalCronDelivery(ctx context.Context) (map[string]any, error) {
	store, closeStore, err := openCronStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return cronstate.AuditUndeliverablePushJobs(ctx, store)
}

func repairLocalCronDelivery(ctx context.Context, id, mode, channel, recipient string) (map[string]any, error) {
	store, closeStore, err := openCronStore()
	if err != nil {
		return nil, err
	}
	defer closeStore()
	return cronstate.RepairJobDelivery(ctx, store, id, mode, channel, recipient)
}

func openCronStore() (*db.Store, func(), error) {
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
		return nil, func() {}, fmt.Errorf("read cron database: %w", err)
	}
	restoreLogLevel := suppressCronInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return nil, func() {}, fmt.Errorf("open cron database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

func suppressCronInfoLogs() func() {
	previous := zerolog.GlobalLevel()
	if previous <= zerolog.InfoLevel {
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
		return func() { zerolog.SetGlobalLevel(previous) }
	}
	return func() {}
}

func commandContext(cmd *cobra.Command) context.Context {
	if cmd == nil || cmd.Context() == nil {
		return context.Background()
	}
	return cmd.Context()
}
