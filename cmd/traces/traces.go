// Package traces provides the `roboticus traces` command group for reading the
// per-turn diagnostic captures recorded in turn_diagnostics. Its first surface,
// `traces prompt`, prints a turn's bounded assembled-prompt capture
// (request_messages_json) readably — role + content per message, with visible
// markers when a message was truncated or the turn was clipped — so the operator
// can diagnose history-bleed (raw prior-turn lines vs injected recall) without
// hand-writing SQL against state.db.
package traces

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// defaultSessionLimit bounds how many recent turns `--session` walks when the
// operator does not pass an explicit --limit.
const defaultSessionLimit = 5

// capturedMessage mirrors the bounded per-message capture shape written by the
// pipeline (internal/pipeline/assembled_prompt_capture.go). Decoded here for
// read-only rendering; the writer owns the canonical type.
type capturedMessage struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	Truncated  bool   `json:"truncated"`
	TotalBytes int    `json:"total_bytes"`
}

// capturedPrompt mirrors the bounded per-turn capture shape written by the
// pipeline. TotalMessages is the count actually assembled (so a reader can tell
// how many were dropped under the cap); Clipped marks that the per-turn byte cap
// forced messages to be dropped.
type capturedPrompt struct {
	Messages      []capturedMessage `json:"messages"`
	TotalMessages int               `json:"total_messages"`
	Clipped       bool              `json:"clipped"`
}

// Commands returns the traces command group for registration in root.
func Commands() []*cobra.Command {
	tracesCmd := &cobra.Command{
		Use:   "traces",
		Short: "Read per-turn diagnostic captures (assembled prompt, history-bleed RCA)",
	}
	tracesCmd.AddCommand(newPromptCmd())
	return []*cobra.Command{tracesCmd}
}

func newPromptCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "prompt [turn_id]",
		Short: "Print a turn's captured assembled prompt (roles + content)",
		Long: "Renders the bounded assembled-prompt capture recorded for a turn in " +
			"turn_diagnostics: each message's role and content, with a marker when a " +
			"message was truncated or the turn was clipped. Pass a turn_id, or use " +
			"--session <id> to walk the most-recent turns of a session. The role tells " +
			"raw history (prior user/assistant turns) apart from injected recall " +
			"(system/context messages) when diagnosing a history bleed.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			session, _ := cmd.Flags().GetString("session")
			limit, _ := cmd.Flags().GetInt("limit")
			turnID := ""
			if len(args) == 1 {
				turnID = strings.TrimSpace(args[0])
			}
			if turnID == "" && strings.TrimSpace(session) == "" {
				return fmt.Errorf("provide a turn_id or --session <id>")
			}
			return runPrompt(cmd.Context(), turnID, strings.TrimSpace(session), limit)
		},
	}
	cmd.Flags().String("session", "", "walk the most-recent turns of this session id")
	cmd.Flags().Int("limit", 0, fmt.Sprintf("max turns to show with --session (default %d)", defaultSessionLimit))
	return cmd
}

// runPrompt opens the configured store read-only and renders either a single
// turn's capture (turnID) or the most-recent turns of a session (sessionID).
func runPrompt(ctx context.Context, turnID, sessionID string, limit int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	store, closeStore, err := openStore()
	if err != nil {
		return err
	}
	defer closeStore()
	rq := db.NewRouteQueries(store)

	if turnID != "" {
		return renderTurn(ctx, rq, turnID)
	}
	if limit <= 0 {
		limit = defaultSessionLimit
	}
	return renderSession(ctx, rq, sessionID, limit)
}

// openStore opens the configured state DB. Read-only at the call site (only
// SELECTs are issued); failures are surfaced, never swallowed.
func openStore() (*db.Store, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	dbPath := strings.TrimSpace(cfg.Database.Path)
	if dbPath == "" {
		dbPath = core.DefaultConfig().Database.Path
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil, func() {}, fmt.Errorf("state database not found at %s: %w", dbPath, err)
	}
	store, err := db.Open(dbPath)
	if err != nil {
		return nil, func() {}, fmt.Errorf("open database: %w", err)
	}
	return store, func() { _ = store.Close() }, nil
}

// renderTurn prints one turn's assembled-prompt capture.
func renderTurn(ctx context.Context, rq *db.RouteQueries, turnID string) error {
	var raw string
	switch err := rq.GetTurnAssembledPrompt(ctx, turnID).Scan(&raw); {
	case err == sql.ErrNoRows:
		cmdutil.PrintSection("Assembled prompt — " + turnID)
		cmdutil.PrintWarn("no turn_diagnostics row found for turn %q", turnID)
		return nil
	case err != nil:
		return fmt.Errorf("read assembled prompt: %w", err)
	}
	cmdutil.PrintSection("Assembled prompt — " + turnID)
	renderCapture(raw)
	return nil
}

// renderSession prints the assembled-prompt captures for the most-recent turns
// of a session, newest first.
func renderSession(ctx context.Context, rq *db.RouteQueries, sessionID string, limit int) error {
	rows, err := rq.ListSessionAssembledPrompts(ctx, sessionID, limit)
	if err != nil {
		return fmt.Errorf("read session prompts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	shown := 0
	for rows.Next() {
		var turnID, createdAt, raw string
		if err := rows.Scan(&turnID, &createdAt, &raw); err != nil {
			return fmt.Errorf("scan session prompt: %w", err)
		}
		cmdutil.PrintSection(fmt.Sprintf("Assembled prompt — %s  (%s)", turnID, createdAt))
		renderCapture(raw)
		shown++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate session prompts: %w", err)
	}
	if shown == 0 {
		cmdutil.PrintSection("Assembled prompt — session " + sessionID)
		cmdutil.PrintWarn("no turn_diagnostics rows found for session %q", sessionID)
	}
	return nil
}

// renderCapture decodes and prints a single capture payload. An empty/null
// payload is surfaced honestly (the column is unset for pre-capture turns or when
// capture failed) rather than printing nothing.
func renderCapture(raw string) {
	t := cmdutil.CLITheme()
	if strings.TrimSpace(raw) == "" {
		cmdutil.PrintNote("no assembled prompt captured for this turn (request_messages_json is empty)")
		return
	}
	var decoded capturedPrompt
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		cmdutil.PrintWarn("assembled prompt capture is present but unparseable: %v", err)
		return
	}

	shown := len(decoded.Messages)
	cmdutil.PrintNote("%d of %d messages shown", shown, decoded.TotalMessages)
	if decoded.Clipped || shown < decoded.TotalMessages {
		cmdutil.PrintWarn("turn was clipped: %d message(s) dropped under the per-turn capture cap", decoded.TotalMessages-shown)
	}

	for i, m := range decoded.Messages {
		header := fmt.Sprintf("[%d] %s", i, t.CLIRoleLabel(m.Role))
		fmt.Printf("\n  %s\n", header)
		if m.Truncated {
			cmdutil.PrintWarn("content truncated to %d of %d bytes", len(m.Content), m.TotalBytes)
		}
		fmt.Printf("%s\n", indentContent(m.Content))
	}
}

// indentContent indents every line of message content by 4 spaces so multi-line
// content stays visually grouped under its role header and greppable.
func indentContent(content string) string {
	if content == "" {
		return "    " + cmdutil.CLITheme().CLIMuted("(empty)")
	}
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		lines[i] = "    " + line
	}
	return strings.Join(lines, "\n")
}
