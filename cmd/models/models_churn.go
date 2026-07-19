package models

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/db"
)

// churnTurnRow is one turn's model-call accounting, read from turn_diagnostics.
type churnTurnRow struct {
	turnID             string
	createdAt          string
	modelCalls         int // inference_attempts == count(model_attempt_started); every actual call to the model
	guardRetries       int
	verifierRetries    int
	fallbacks          int
	replaySuppressions int
	toolCalls          int
	promptTokens       int
	decodeTokens       int
}

// wasted is the model calls this turn spent NOT advancing the task: retries a
// guard or verifier forced, provider fallbacks (a re-call on another provider),
// and suppressed tool replays. A multi-pass ReAct turn (modelCalls > 1 with no
// retries) is legitimate step-by-step reasoning, NOT waste — verified from
// recorded state (inference_attempts == model_attempt_started, retries 0), so it
// is deliberately excluded here.
func (r churnTurnRow) wasted() int {
	return r.guardRetries + r.verifierRetries + r.fallbacks + r.replaySuppressions
}

type churnReport struct {
	sessionID    string
	turns        int
	totalCalls   int
	wastedCalls  int
	guardRetries int
	verifierRt   int
	fallbacks    int
	replaySupp   int
	promptTokens int
	decodeTokens int
	perTurn      []churnTurnRow
}

// churnRatio is wasted model calls over total model calls (0 = every call
// advanced the task; higher = more retry/fallback churn).
func (r churnReport) churnRatio() float64 {
	if r.totalCalls == 0 {
		return 0
	}
	return float64(r.wastedCalls) / float64(r.totalCalls)
}

func computeChurn(sessionID string, rows []churnTurnRow) churnReport {
	rep := churnReport{sessionID: sessionID, turns: len(rows), perTurn: rows}
	for _, t := range rows {
		rep.totalCalls += t.modelCalls
		rep.wastedCalls += t.wasted()
		rep.guardRetries += t.guardRetries
		rep.verifierRt += t.verifierRetries
		rep.fallbacks += t.fallbacks
		rep.replaySupp += t.replaySuppressions
		rep.promptTokens += t.promptTokens
		rep.decodeTokens += t.decodeTokens
	}
	return rep
}

var modelsChurnCmd = &cobra.Command{
	Use:   "churn [session-id]",
	Short: "Wasted-call churn for a session's calls to the model",
	Long: "Reports per-turn and per-session model-call churn from recorded turn\n" +
		"diagnostics: total calls to the model, and the WASTED ones (guard/verifier\n" +
		"retries, provider fallbacks, suppressed tool replays) that did not advance\n" +
		"the task. Defaults to the most recent session; safe to re-run live during a\n" +
		"workflow to watch churn accumulate. Legitimate multi-pass reasoning is NOT\n" +
		"counted as waste.",
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		store, closeStore, err := cmdutil.OpenStore()
		if err != nil {
			return err
		}
		defer closeStore()

		sessionID := ""
		if len(args) == 1 {
			sessionID = args[0]
		} else {
			sessionID, err = latestChurnSession(cmd.Context(), store)
			if err != nil {
				return err
			}
			if sessionID == "" {
				return fmt.Errorf("no sessions with recorded turn diagnostics")
			}
		}

		rows, err := loadChurnRows(cmd.Context(), store, sessionID)
		if err != nil {
			return err
		}
		renderChurn(computeChurn(sessionID, rows))
		return nil
	},
}

func latestChurnSession(ctx context.Context, store *db.Store) (string, error) {
	var id string
	err := store.QueryRowContext(ctx,
		`SELECT session_id FROM turn_diagnostics WHERE session_id != '' ORDER BY created_at DESC LIMIT 1`,
	).Scan(&id)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return "", nil
		}
		return "", err
	}
	return id, nil
}

func loadChurnRows(ctx context.Context, store *db.Store, sessionID string) ([]churnTurnRow, error) {
	rows, err := store.QueryContext(ctx,
		`SELECT turn_id, created_at, inference_attempts, guard_retry_count, verifier_retry_count,
		        fallback_count, replay_suppression_count, tool_call_count,
		        prompt_tokens_total, decode_tokens_total
		 FROM turn_diagnostics WHERE session_id = ? ORDER BY created_at ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []churnTurnRow
	for rows.Next() {
		var t churnTurnRow
		if err := rows.Scan(&t.turnID, &t.createdAt, &t.modelCalls, &t.guardRetries, &t.verifierRetries,
			&t.fallbacks, &t.replaySuppressions, &t.toolCalls, &t.promptTokens, &t.decodeTokens); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func renderChurn(r churnReport) {
	_ = printBenchmarkSectionTitle(os.Stdout, "Model-call churn")
	_ = printBenchmarkField(os.Stdout, "Session", r.sessionID)
	_ = printBenchmarkField(os.Stdout, "Turns", fmt.Sprintf("%d", r.turns))
	_ = printBenchmarkField(os.Stdout, "Model calls", fmt.Sprintf("%d total", r.totalCalls))
	_ = printBenchmarkField(os.Stdout, "Wasted", fmt.Sprintf("%d (%.0f%%) — guard %d, verifier %d, fallback %d, replay-suppressed %d",
		r.wastedCalls, r.churnRatio()*100, r.guardRetries, r.verifierRt, r.fallbacks, r.replaySupp))
	_ = printBenchmarkField(os.Stdout, "Tokens", fmt.Sprintf("%d prompt + %d decode", r.promptTokens, r.decodeTokens))

	var table [][]string
	for i, t := range r.perTurn {
		flag := ""
		if t.wasted() > 0 {
			flag = "⚠"
		}
		table = append(table, []string{
			fmt.Sprintf("%d", i+1),
			t.turnID[:min(8, len(t.turnID))],
			fmt.Sprintf("%d", t.modelCalls),
			fmt.Sprintf("%d", t.wasted()),
			fmt.Sprintf("%d/%d/%d/%d", t.guardRetries, t.verifierRetries, t.fallbacks, t.replaySuppressions),
			fmt.Sprintf("%d", t.toolCalls),
			flag,
		})
	}
	if len(table) > 0 {
		cmdutil.OutputTable([]string{"#", "turn", "calls", "wasted", "g/v/f/r", "tools", ""}, table)
	}
}
