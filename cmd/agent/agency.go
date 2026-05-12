package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	agencycore "roboticus/internal/agency"
	"roboticus/internal/agencystate"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

var agencyCmd = &cobra.Command{
	Use:   "agency",
	Short: "Inspect and evaluate agent agency controls",
}

var agencyStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show agency configuration and recent decisions",
	RunE: func(cmd *cobra.Command, args []string) error {
		snapshot, err := readLocalAgencySnapshot(commandContext(cmd))
		if err != nil {
			return err
		}
		printAgencySnapshot(snapshot)
		return nil
	},
}

var agencyEvaluateCmd = &cobra.Command{
	Use:   "evaluate",
	Short: "Run a central agency evaluation without executing candidates",
	RunE: func(cmd *cobra.Command, args []string) error {
		results, err := runLocalAgencyEvaluation(commandContext(cmd))
		if err != nil {
			return err
		}
		printAgencyEvaluation(results)
		return nil
	},
}

func init() {
	agencyCmd.AddCommand(agencyStatusCmd, agencyEvaluateCmd)
}

func readLocalAgencySnapshot(ctx context.Context) (agencystate.Snapshot, error) {
	cfg, store, closeStore, err := openAgencyStore(false)
	if err != nil {
		return agencystate.Snapshot{}, err
	}
	defer closeStore()
	return agencystate.BuildSnapshot(ctx, store, &cfg)
}

func runLocalAgencyEvaluation(ctx context.Context) ([]agencycore.EvaluationResult, error) {
	cfg, store, closeStore, err := openAgencyStore(true)
	if err != nil {
		return nil, err
	}
	defer closeStore()
	service := agencycore.NewService(
		cfg.Agency,
		db.NewAgencyRepository(store),
		agencycore.NewSchedulerProvider(store),
		agencycore.NewTaskProvider(store),
	)
	return service.Evaluate(ctx)
}

func openAgencyStore(requireStore bool) (core.Config, *db.Store, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return core.Config{}, nil, func() {}, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		if requireStore {
			return cfg, nil, func() {}, fmt.Errorf("agency database path is not configured")
		}
		return cfg, nil, func() {}, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if requireStore {
				return cfg, nil, func() {}, fmt.Errorf("agency database not found at %s", dbPath)
			}
			return cfg, nil, func() {}, nil
		}
		return cfg, nil, func() {}, fmt.Errorf("read agency database: %w", err)
	}
	restoreLogLevel := suppressSessionInfoLogs()
	store, err := db.Open(dbPath)
	restoreLogLevel()
	if err != nil {
		return cfg, nil, func() {}, fmt.Errorf("open agency database: %w", err)
	}
	return cfg, store, func() { _ = store.Close() }, nil
}

func printAgencySnapshot(snapshot agencystate.Snapshot) {
	fmt.Printf("Agency: %t\n", snapshot.Enabled)
	fmt.Printf("Agency level: %s\n", snapshot.AgencyLevel)
	fmt.Printf("Autonomy level: %s\n", snapshot.AutonomyLevel)
	fmt.Printf("Cadence: %d minutes\n", snapshot.CadenceMinutes)
	fmt.Printf("Max concurrent tasks: %d\n", snapshot.MaxConcurrentTasks)
	fmt.Printf("Cloud token daily limit: %d\n", snapshot.CloudTokenDailyLimit)
	fmt.Printf("Notification policy: %s\n", snapshot.NotificationPolicy)
	if len(snapshot.AllowedScopes) > 0 {
		fmt.Printf("Allowed scopes: %s\n", strings.Join(snapshot.AllowedScopes, ", "))
	}
	if len(snapshot.AllowedActionClasses) > 0 {
		fmt.Printf("Allowed action classes: %s\n", strings.Join(snapshot.AllowedActionClasses, ", "))
	}
	printDispositionCounts(snapshot.DispositionCounts)
	if len(snapshot.RecentDecisions) == 0 {
		fmt.Println("Recent decisions: none")
		return
	}
	fmt.Println("Recent decisions:")
	limit := len(snapshot.RecentDecisions)
	if limit > 5 {
		limit = 5
	}
	for _, decision := range snapshot.RecentDecisions[:limit] {
		fmt.Printf("  %s [%s] %s -> %s\n", decision.CandidateID, decision.Scope, decision.Summary, decision.Disposition)
	}
}

func printAgencyEvaluation(results []agencycore.EvaluationResult) {
	fmt.Printf("Evaluated candidates: %d\n", len(results))
	counts := map[string]int{}
	for _, result := range results {
		counts[result.Decision.Disposition]++
	}
	printDispositionCounts(counts)
	for _, result := range results {
		fmt.Printf("  %s [%s] %s -> %s (%s)\n",
			result.Decision.CandidateID,
			result.Decision.Scope,
			result.Decision.Summary,
			result.Decision.Disposition,
			result.Outcome,
		)
	}
}

func printDispositionCounts(counts map[string]int) {
	if len(counts) == 0 {
		fmt.Println("Disposition counts: none")
		return
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fmt.Println("Disposition counts:")
	for _, key := range keys {
		fmt.Printf("  %s: %d\n", key, counts[key])
	}
}
