package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"kopos/cmd/internal/cmdutil"
	memorycore "kopos/internal/agent/memory"
	"kopos/internal/core"
	"kopos/internal/daemon"
)

// recallEvalDefaultBudget is the memory budget a turn gets (memory.Config.TotalTokenBudget at boot).
const recallEvalDefaultBudget = 2048

// recallCurvePath is where each run is appended: one JSON line per run, the learning curve of
// the dreaming plan. It is instance data, never part of the repository.
func recallCurvePath(cfg *core.Config) string {
	return filepath.Join(core.InstanceDir(cfg), "eval", "recall-curve.jsonl")
}

// memoryRecallEvalCmd asks the memory questions in a cases file through the retrieval a turn uses,
// on the instance's store, and records one point on the recall curve. Retrieval only reads.
var memoryRecallEvalCmd = &cobra.Command{
	Use:   "recall-eval",
	Short: "Measure recall: ask the memory questions in a cases file and record the score",
	RunE: func(cmd *cobra.Command, args []string) error {
		path, _ := cmd.Flags().GetString("cases")
		budget, _ := cmd.Flags().GetInt("budget")
		noRecord, _ := cmd.Flags().GetBool("no-record")
		legName, _ := cmd.Flags().GetString("leg")
		leg, err := memorycore.ParseSearchCandidate(legName)
		if err != nil {
			return err
		}
		cases, err := memorycore.LoadRecallCases(path)
		if err != nil {
			return err
		}
		store, cfg, closeStore, err := cmdutil.OpenStoreWithConfig()
		if err != nil {
			return err
		}
		defer closeStore()
		mr := daemon.NewLocalRetriever(&cfg, store, leg)
		if noEmbedder, _ := cmd.Flags().GetBool("no-embedder"); !noEmbedder {
			ec, stopEmbedder, err := daemon.LocalEmbedder(commandContext(cmd), &cfg)
			if err != nil {
				return fmt.Errorf("no query embedder (a turn has one; use --no-embedder to measure without): %w", err)
			}
			defer stopEmbedder()
			mr.SetEmbeddingClient(ec)
		}
		score := memorycore.EvaluateRecall(commandContext(cmd), mr,
			memorycore.RecallEvalSession, cases, budget)
		out := map[string]any{"score": score}
		if !noRecord {
			curve := recallCurvePath(&cfg)
			if err := appendJSONLine(curve, score); err != nil {
				return fmt.Errorf("the score was not recorded on the curve: %w", err)
			}
			out["recorded_to"] = curve
		}
		cmdutil.PrintJSON(out)
		return nil
	},
}

func appendJSONLine(path string, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func init() {
	memoryRecallEvalCmd.Flags().String("cases", "", "JSON file of recall cases: [{\"id\",\"query\",\"expect\":[...]}]")
	memoryRecallEvalCmd.Flags().Int("budget", recallEvalDefaultBudget, "memory budget in tokens")
	memoryRecallEvalCmd.Flags().Bool("no-record", false, "do not add this run to the recall curve")
	memoryRecallEvalCmd.Flags().Bool("no-embedder", false, "measure without a query embedder (a turn in the daemon has one)")
	memoryRecallEvalCmd.Flags().String("leg", string(memorycore.SearchCurrent), "search candidate of the memory search bake-off (docs/decisions/2026-12-09-memory-search.md)")
	_ = memoryRecallEvalCmd.MarkFlagRequired("cases")
	memoryCmd.AddCommand(memoryRecallEvalCmd)
}
