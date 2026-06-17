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
	candidates := db.NewAgencyCandidateRepository(store)
	service := agencycore.NewService(
		cfg.Agency,
		db.NewAgencyRepository(store),
		agencycore.NewSchedulerProvider(candidates),
		agencycore.NewTaskProvider(candidates),
		agencycore.NewMemoryProvider(candidates),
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
	store, err := db.Open(dbPath)
	if err != nil {
		return cfg, nil, func() {}, fmt.Errorf("open agency database: %w", err)
	}
	return cfg, store, func() { _ = store.Close() }, nil
}

func printAgencySnapshot(snapshot agencystate.Snapshot) {
	printAgentField("Agency", fmt.Sprint(snapshot.Enabled))
	printAgentField("Agency level", snapshot.AgencyLevel)
	printAgentField("Autonomy level", snapshot.AutonomyLevel)
	printAgentField("Cadence", fmt.Sprintf("%d minutes", snapshot.CadenceMinutes))
	printAgentField("Max concurrent tasks", fmt.Sprint(snapshot.MaxConcurrentTasks))
	printAgentField("Cloud token daily limit", fmt.Sprint(snapshot.CloudTokenDailyLimit))
	printAgentField("Notification policy", snapshot.NotificationPolicy)
	if len(snapshot.AllowedScopes) > 0 {
		printAgentField("Allowed scopes", strings.Join(snapshot.AllowedScopes, ", "))
	}
	if len(snapshot.AllowedActionClasses) > 0 {
		printAgentField("Allowed action classes", strings.Join(snapshot.AllowedActionClasses, ", "))
	}
	printLastAgencyEvaluation(snapshot.LastEvaluation)
	printDispositionCounts(snapshot.DispositionCounts)
	if len(snapshot.RecentDecisions) == 0 {
		printAgentField("Recent decisions", "none")
		return
	}
	limit := len(snapshot.RecentDecisions)
	if limit > 5 {
		limit = 5
	}
	rows := make([][]string, 0, limit)
	for _, decision := range snapshot.RecentDecisions[:limit] {
		rows = append(rows, []string{decision.CandidateID, decision.Scope, decision.Summary, decision.Disposition, decision.Outcome})
	}
	cmdutil.OutputTable([]string{"Candidate", "Scope", "Summary", "Disposition", "Outcome"}, rows)
}

func printLastAgencyEvaluation(evaluation *agencystate.EvaluationRecord) {
	if evaluation == nil {
		printAgentField("Last evaluation", "none")
		return
	}
	printAgentField("Last evaluation", fmt.Sprintf(
		"%s at %s (%d candidate(s), %d provider(s))",
		evaluation.Outcome,
		evaluation.CreatedAt,
		evaluation.CandidateCount,
		evaluation.ProviderCount,
	))
	if strings.TrimSpace(evaluation.Error) != "" {
		printAgentField("Last evaluation error", evaluation.Error)
	}
	rows := make([][]string, 0, len(evaluation.Providers))
	for _, provider := range evaluation.Providers {
		rows = append(rows, []string{
			provider.Provider,
			fmt.Sprint(provider.CandidatesDiscovered),
			fmt.Sprint(provider.CandidatesIncluded),
			fmt.Sprint(provider.SkippedByAgencyLevel),
		})
	}
	if len(rows) > 0 {
		cmdutil.OutputTable([]string{"Provider", "Discovered", "Included", "Skipped"}, rows)
	}
}

func printAgencyEvaluation(results []agencycore.EvaluationResult) {
	printAgentField("Evaluated candidates", fmt.Sprint(len(results)))
	counts := map[string]int{}
	for _, result := range results {
		counts[result.Decision.Disposition]++
	}
	printDispositionCounts(counts)
	rows := make([][]string, 0, len(results))
	for _, result := range results {
		rows = append(rows, []string{
			result.Decision.CandidateID,
			result.Decision.Scope,
			result.Decision.Summary,
			result.Decision.Disposition,
			result.Outcome,
		})
	}
	cmdutil.OutputTable([]string{"Candidate", "Scope", "Summary", "Disposition", "Outcome"}, rows)
}

func printDispositionCounts(counts map[string]int) {
	if len(counts) == 0 {
		printAgentField("Disposition counts", "none")
		return
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	rows := make([][]string, 0, len(keys))
	for _, key := range keys {
		rows = append(rows, []string{key, fmt.Sprint(counts[key])})
	}
	cmdutil.OutputTable([]string{"Disposition", "Count"}, rows)
}
