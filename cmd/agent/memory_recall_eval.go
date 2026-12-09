package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"kopos/cmd/internal/cmdutil"
	memorycore "kopos/internal/agent/memory"
)

// recallEvalTimeout bounds one evaluation: each case is one retrieval, with an embedding call.
const recallEvalTimeout = 5 * time.Minute

// memoryRecallEvalCmd asks the running daemon the recall questions and records one point on the
// recall curve. It goes through the daemon so the evaluation uses the retrieval, embedder and
// configuration of a real turn. A down daemon is an error: there is no local substitute.
var memoryRecallEvalCmd = &cobra.Command{
	Use:   "recall-eval",
	Short: "Measure recall: ask the memory questions in a cases file and record the score",
	RunE: func(cmd *cobra.Command, args []string) error {
		path, _ := cmd.Flags().GetString("cases")
		budget, _ := cmd.Flags().GetInt("budget")
		noRecord, _ := cmd.Flags().GetBool("no-record")
		cases, err := memorycore.LoadRecallCases(path)
		if err != nil {
			return err
		}
		record := !noRecord
		body, _ := json.Marshal(map[string]any{"cases": cases, "budget_tokens": budget, "record": record})
		base := strings.TrimSpace(viper.GetString("gateway.url"))
		if base == "" {
			base = defaultDaemonBaseURL
		}
		req, err := http.NewRequestWithContext(commandContext(cmd), http.MethodPost,
			strings.TrimRight(base, "/")+"/api/memory/recall-eval", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if key := cmdutil.DaemonAPIKey(); key != "" {
			req.Header.Set("X-Api-Key", key)
		}
		resp, err := (&http.Client{Timeout: recallEvalTimeout}).Do(req)
		if err != nil {
			return fmt.Errorf("could not reach the daemon at %s: %w", base, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("HTTP %d: %w", resp.StatusCode, errDaemonRefused)
		}
		var data map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
			return fmt.Errorf("decoding recall-eval response: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("daemon returned HTTP %d: %v", resp.StatusCode, data)
		}
		cmdutil.PrintJSON(data)
		if msg, ok := data["record_error"].(string); ok {
			return errors.New("the score was not recorded on the curve: " + msg)
		}
		return nil
	},
}

func init() {
	memoryRecallEvalCmd.Flags().String("cases", "", "JSON file of recall cases: [{\"id\",\"query\",\"expect\":[...]}]")
	memoryRecallEvalCmd.Flags().Int("budget", 0, "memory budget in tokens (0: the turn default)")
	memoryRecallEvalCmd.Flags().Bool("no-record", false, "do not add this run to the recall curve")
	_ = memoryRecallEvalCmd.MarkFlagRequired("cases")
	memoryCmd.AddCommand(memoryRecallEvalCmd)
}
