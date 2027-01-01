// replay.go measures what the CURRENT code would have delivered into the model's context for
// payloads that were actually recorded, rather than comparing two live runs.
//
// This exists because the obvious comparison is not a measurement. Re-running a live web workflow
// and diffing the numbers against sessions recorded weeks earlier conflates the code change with
// everything else that moved in between: the third-party site, the model, the wording of the task.
// A delta from that is uninterpretable, and presenting it as proof of an improvement would be
// exactly the unfalsifiable story this release has spent its time removing.
//
// Replay is controlled: the recorded tool_calls hold the EXACT bytes each tool returned, so feeding
// them back through the current shaping and budgeting paths isolates the code change and nothing
// else. Identical input, two code versions, deterministic output. It also stays useful after this
// release -- any future change to shaping or budgeting can be measured the same way, against real
// payloads instead of a synthetic fixture.
package traces

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/agent"
	"roboticus/internal/browser"
	"roboticus/internal/core"
)

func newReplayCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "replay",
		Short: "Measure what today's shaping and budgeting would deliver for recorded tool payloads",
		Long: "Reads the exact bytes each tool returned in recorded sessions and feeds them through " +
			"the CURRENT read-shaping, tool-result budget, and content-addressed parking, reporting " +
			"what would reach the model's context now versus what did then.\n\n" +
			"This is a controlled comparison: identical inputs, one code change. Diffing two live " +
			"runs instead would conflate the code with the site, the model, and the task.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			since, _ := cmd.Flags().GetString("since")
			return runReplay(cmd.Context(), strings.TrimSpace(since))
		},
	}
	cmd.Flags().String("since", "", "only replay tool calls at or after this datetime (e.g. 2026-07-19)")
	return cmd
}

type replayTally struct {
	calls        int
	recorded     int64 // bytes the tool returned, i.e. what entered context then
	delivered    int64 // bytes that would enter context now
	parked       int64 // bytes moved out of context but kept retrievable
	dedupSaved   int64 // bytes never re-parked because the payload was already held
	shapedCalls  int
	boundedCalls int
}

func runReplay(ctx context.Context, since string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	store, closeStore, err := cmdutil.OpenStore()
	if err != nil {
		return err
	}
	defer closeStore()

	where, args := "LENGTH(COALESCE(tc.output,'')) > 0", []any{}
	if since != "" {
		where += " AND tc.created_at >= ?"
		args = append(args, since)
	}
	rows, err := store.QueryContext(ctx,
		"SELECT tc.tool_name, tc.output FROM tool_calls tc WHERE "+where+" ORDER BY tc.created_at", args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	byTool := map[string]*replayTally{}
	total := &replayTally{}
	// Content addressing is per-session in production; replaying globally is the conservative
	// direction -- it can only over-count dedup if a payload recurred across sessions, so the
	// per-tool figures below are reported without it and only the parking line uses it.
	seenPayload := map[[32]byte]bool{}

	for rows.Next() {
		var tool, output string
		if err := rows.Scan(&tool, &output); err != nil {
			return err
		}
		t := byTool[tool]
		if t == nil {
			t = &replayTally{}
			byTool[tool] = t
		}
		t.calls++
		t.recorded += int64(len(output))
		total.calls++
		total.recorded += int64(len(output))

		// 1. read_page shaping: salience-ordered and bounded, replacing a blind byte cut.
		model := output
		if shaped, ok := browser.ShapeReadPageForModel([]byte(output), maxReplayBrowserChars); ok {
			model = shaped
			t.shapedCalls++
			total.shapedCalls++
		}

		// 2. the general per-result context budget, which every tool now passes through.
		bounded, overflow := agent.BoundToolResult(model, core.DefaultToolResultContextBytes)
		if overflow != "" {
			t.boundedCalls++
			total.boundedCalls++
			digest := sha256.Sum256([]byte(overflow))
			if seenPayload[digest] {
				t.dedupSaved += int64(len(overflow))
				total.dedupSaved += int64(len(overflow))
			} else {
				seenPayload[digest] = true
				t.parked += int64(len(overflow))
				total.parked += int64(len(overflow))
			}
		}
		t.delivered += int64(len(bounded))
		total.delivered += int64(len(bounded))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if total.calls == 0 {
		fmt.Println("No recorded tool output in range.")
		return nil
	}

	fmt.Printf("%-22s %6s %12s %12s %9s\n", "tool", "calls", "was(KB)", "now(KB)", "reduction")
	for _, tool := range sortedTools(byTool) {
		t := byTool[tool]
		fmt.Printf("%-22s %6d %12.0f %12.0f %8.0f%%\n",
			tool, t.calls, kb(t.recorded), kb(t.delivered), reduction(t.recorded, t.delivered))
	}
	fmt.Printf("\n%-22s %6d %12.0f %12.0f %8.0f%%\n",
		"TOTAL into context", total.calls, kb(total.recorded), kb(total.delivered),
		reduction(total.recorded, total.delivered))
	fmt.Printf("%d results shaped, %d bounded; %.0f KB parked retrievably, %.0f KB never re-parked (already held)\n",
		total.shapedCalls, total.boundedCalls, kb(total.parked), kb(total.dedupSaved))
	fmt.Println("\nControlled: identical recorded inputs through the current code. Not a live A/B.")
	return nil
}

// maxReplayBrowserChars mirrors the browser tools' per-result cap so replay shapes payloads the
// same way production does; a different number here would measure something production never does.
const maxReplayBrowserChars = 20000

func kb(b int64) float64 { return float64(b) / 1024 }

func reduction(was, now int64) float64 {
	if was == 0 {
		return 0
	}
	return 100 * float64(was-now) / float64(was)
}

func sortedTools(m map[string]*replayTally) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	// Biggest recorded payloads first: that is where a shaping change actually matters.
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if m[out[j]].recorded > m[out[i]].recorded {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
