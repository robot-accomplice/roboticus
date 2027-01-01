package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	memorycore "roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
)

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
		legNames, _ := cmd.Flags().GetStringSlice("leg")
		var legs []memorycore.SearchCandidate
		for _, name := range legNames {
			leg, err := memorycore.ParseSearchCandidate(strings.TrimSpace(name))
			if err != nil {
				return err
			}
			legs = append(legs, leg)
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
		if budget == 0 {
			budget = cfg.Memory.RetrievalSettings().TurnBudgetTokens
		}
		mrs := make([]memorycore.RecallRetriever, len(legs))
		retrievers := make([]*memorycore.Retriever, len(legs))
		for i, leg := range legs {
			retrievers[i] = daemon.NewLocalRetriever(&cfg, store, leg)
			mrs[i] = retrievers[i]
		}
		if noEmbedder, _ := cmd.Flags().GetBool("no-embedder"); !noEmbedder {
			ec, stopEmbedder, err := daemon.LocalEmbedder(commandContext(cmd), &cfg)
			if err != nil {
				return fmt.Errorf("no query embedder (a turn has one; use --no-embedder to measure without): %w", err)
			}
			defer stopEmbedder()
			for _, mr := range retrievers {
				mr.SetEmbeddingClient(ec)
			}
		}
		vectorIndex, closeIndex := daemon.LocalVectorIndex(commandContext(cmd), &cfg, store)
		defer closeIndex()
		for _, mr := range retrievers {
			mr.SetVectorIndex(vectorIndex)
		}
		if slices.Contains(legs, memorycore.SearchQueryExpansion) {
			completer, stopModel, err := daemon.LocalCompleter(commandContext(cmd), &cfg, store)
			if err != nil {
				return fmt.Errorf("query-expansion needs the chat model: %w", err)
			}
			defer stopModel()
			for _, mr := range retrievers {
				mr.SetCompleter(completer)
			}
		}
		evalCtx := commandContext(cmd)
		if show, _ := cmd.Flags().GetBool("show-band"); show {
			evalCtx = memorycore.WithRecallBand(evalCtx)
		}
		scores := memorycore.EvaluateRecallLegs(evalCtx, mrs,
			memorycore.RecallEvalSession, cases, budget)
		out := map[string]any{"scores": scores}
		if !noRecord {
			curve := recallCurvePath(&cfg)
			for _, score := range scores {
				if err := appendJSONLine(curve, score); err != nil {
					return fmt.Errorf("the score was not recorded on the curve: %w", err)
				}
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
	memoryRecallEvalCmd.Flags().Int("budget", 0, "memory budget in tokens (0 = the budget a turn gets: memory.turn_budget_tokens)")
	memoryRecallEvalCmd.Flags().Bool("no-record", false, "do not add this run to the recall curve")
	memoryRecallEvalCmd.Flags().Bool("show-band", false, "keep the memory text of each case in the result, to find why a case missed")
	memoryRecallEvalCmd.Flags().Bool("no-embedder", false, "measure without a query embedder (a turn in the daemon has one)")
	memoryRecallEvalCmd.Flags().StringSlice("leg", []string{string(memorycore.SearchDefault)},
		"search candidates of the memory search bake-off, comma-separated; each case is asked of all of them in turn (docs/decisions/2026-12-09-memory-search.md)")
	_ = memoryRecallEvalCmd.MarkFlagRequired("cases")
	memoryCmd.AddCommand(memoryRecallEvalCmd)
}
