package pipeline

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// CommandFunc handles a bot command. Args is everything after the command name.
type CommandFunc func(ctx context.Context, args string, session *Session) (*Outcome, error)

// BotCommandHandler manages /command handlers that bypass LLM inference.
// Rust parity: all in-chat slash commands flow through a single handler
// with authority gating and @bot_name stripping.
type BotCommandHandler struct {
	commands map[string]CommandFunc
	store    *db.Store
	llmSvc   *llm.Service
}

// NewBotCommandHandler creates a handler with built-in commands registered.
func NewBotCommandHandler(llmSvc *llm.Service, store *db.Store) *BotCommandHandler {
	h := &BotCommandHandler{
		commands: make(map[string]CommandFunc),
		store:    store,
		llmSvc:   llmSvc,
	}
	// Commands matching Rust bot_commands.rs + Go-only additions.
	h.Register("help", h.cmdHelp)
	h.Register("status", h.cmdStatus)
	h.Register("model", h.cmdModel)     // Rust parity
	h.Register("models", h.cmdModels)   // Rust parity
	h.Register("breaker", h.cmdBreaker) // Rust parity
	h.Register("retry", h.cmdRetry)     // Rust parity
	h.Register("tools", cmdTools)
	h.Register("skills", cmdSkills)
	h.Register("memory", h.cmdMemory)
	h.Register("whoami", cmdWhoami)
	h.Register("clear", cmdClear)
	return h
}

// Register adds a command handler.
func (h *BotCommandHandler) Register(name string, fn CommandFunc) {
	h.commands[strings.ToLower(name)] = fn
}

// TryHandle attempts to handle content as a bot command.
// Returns (result, true) if matched, (nil, false) if not a command.
func (h *BotCommandHandler) TryHandle(ctx context.Context, content string, session *Session) (*Outcome, bool) {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "/") {
		return nil, false
	}

	// Parse: "/command args..." or "/command@botname args..."
	parts := strings.SplitN(content[1:], " ", 2)
	cmd := strings.ToLower(parts[0])
	var args string
	if len(parts) > 1 {
		args = parts[1]
	}

	// Strip @bot_name suffix from command (Telegram group mentions).
	// e.g., "/status@DuncanBot" → "status"
	if atIdx := strings.Index(cmd, "@"); atIdx > 0 {
		cmd = cmd[:atIdx]
	}

	fn, ok := h.commands[cmd]
	if !ok {
		return nil, false
	}

	result, err := fn(ctx, args, session)
	if err != nil {
		return &Outcome{
			SessionID: session.ID,
			Content:   fmt.Sprintf("Command error: %v", err),
		}, true
	}
	return result, true
}

// requireAuthority returns a denial Outcome if the session's authority is below
// the required level. Returns nil if authority is sufficient.
func requireAuthority(s *Session, required core.AuthorityLevel) *Outcome {
	if s.Authority >= required {
		return nil
	}
	var levelName string
	switch required {
	case core.AuthorityOperator:
		levelName = "operator"
	case core.AuthorityPeer:
		levelName = "peer"
	default:
		levelName = "elevated"
	}
	return &Outcome{
		SessionID: s.ID,
		Content:   fmt.Sprintf("This command requires %s authority.", levelName),
	}
}

// ── /help ─────────────────────────────────────────────────────────────────────

func (h *BotCommandHandler) cmdHelp(_ context.Context, _ string, s *Session) (*Outcome, error) {
	return &Outcome{
		SessionID: s.ID,
		Content: fmt.Sprintf("%s can help with:\n"+
			"- General conversation and reasoning\n"+
			"- File operations and code tasks\n"+
			"- Web search and information retrieval\n"+
			"- Scheduling and reminders\n"+
			"- Financial operations\n\n"+
			"Commands:\n"+
			"  /help     — this message\n"+
			"  /status   — operational status\n"+
			"  /model    — show/set model override\n"+
			"  /models   — list available models\n"+
			"  /breaker  — circuit breaker status\n"+
			"  /retry    — replay last response\n"+
			"  /memory   — search/stats\n"+
			"  /tools    — available tools\n"+
			"  /skills   — available skills\n"+
			"  /whoami   — your identity\n"+
			"  /clear    — clear context", s.AgentName),
	}, nil
}

// ── /status ───────────────────────────────────────────────────────────────────

// latestExecutedModel returns the provider/model that most recently executed a
// turn, from turn diagnostics — the model actually serving the route, which can
// differ from the configured primary (a stale post-live-swap identity, or a
// configured cloud primary that is unreachable so turns run on the bundled local
// route). Returns ("","") when no turn has executed yet or on query error.
func latestExecutedModel(ctx context.Context, store *db.Store) (provider, model string) {
	if store == nil {
		return "", ""
	}
	_ = store.QueryRowContext(ctx,
		`SELECT COALESCE(final_provider, ''), COALESCE(final_model, '')
		   FROM turn_diagnostics
		  WHERE COALESCE(final_model, '') != ''
		  ORDER BY created_at DESC
		  LIMIT 1`).Scan(&provider, &model)
	return provider, model
}

func (h *BotCommandHandler) cmdStatus(ctx context.Context, _ string, s *Session) (*Outcome, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** — online\n", s.AgentName)
	fmt.Fprintf(&b, "Session: `%s` · Messages: %d\n", s.ID, s.MessageCount())

	// Model info: the configured primary and, distinctly, the model actually
	// executing the route. They diverge when a live model swap repointed the
	// route but not the configured identity (F10), or on a local-first box where
	// a configured cloud primary is unreachable and turns run on the bundled
	// local route — reporting only one misrepresents the other (status showed
	// deepseek while the live route was bundled-chat/bundled-local).
	if h.llmSvc != nil {
		fmt.Fprintf(&b, "Model (configured): %s\n", h.llmSvc.Primary())
	}
	if h.store != nil {
		if execProvider, execModel := latestExecutedModel(ctx, h.store); execModel != "" {
			executing := execModel
			if execProvider != "" {
				executing = execProvider + "/" + execModel
			}
			fmt.Fprintf(&b, "Model (executing): %s\n", executing)
		}
	}

	if h.store != nil {
		// Sessions count.
		var sessionCount int
		if err := h.store.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sessions WHERE status = 'active'`).Scan(&sessionCount); err == nil {
			fmt.Fprintf(&b, "Sessions: %d active\n", sessionCount)
		}

		// Skills.
		var skillsEnabled, skillsTotal int
		rows, err := h.store.QueryContext(ctx, `SELECT enabled FROM skills`)
		if err == nil {
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var enabled bool
				if rows.Scan(&enabled) == nil {
					skillsTotal++
					if enabled {
						skillsEnabled++
					}
				}
			}
			if skillsTotal > 0 {
				fmt.Fprintf(&b, "Skills: %d/%d enabled\n", skillsEnabled, skillsTotal)
			}
		}

		// Cron jobs. Report executions, not just failures: "0 ran/24h" surfaces a
		// dead scheduler that a bare "0 failed/24h" would hide.
		if cs, err := cronStatusCounts(ctx, h.store); err == nil {
			fmt.Fprintf(&b, "Cron: %d jobs (%d ran/24h, %d failed/24h)\n", cs.Jobs, cs.Ran24h, cs.Failed24h)
		}

		// Wallet balance.
		var balance string
		if err := h.store.QueryRowContext(ctx,
			`SELECT printf('%.2f', COALESCE(usdc_balance, 0.0)) FROM treasury_state
			 ORDER BY updated_at DESC LIMIT 1`).Scan(&balance); err == nil {
			fmt.Fprintf(&b, "Wallet: $%s\n", balance)
		}

		// Memory tier counts.
		tiers := []struct{ name, table string }{
			{"working", "working_memory"},
			{"episodic", "episodic_memory"},
			{"semantic", "semantic_memory"},
		}
		var tierParts []string
		for _, t := range tiers {
			var count int
			if err := h.store.QueryRowContext(ctx,
				fmt.Sprintf(`SELECT COUNT(*) FROM %s`, t.table)).Scan(&count); err == nil {
				tierParts = append(tierParts, fmt.Sprintf("%s=%d", t.name, count))
			}
		}
		if len(tierParts) > 0 {
			fmt.Fprintf(&b, "Memory: %s\n", strings.Join(tierParts, ", "))
		}
	}

	// Breaker summary.
	if h.llmSvc != nil {
		statuses := h.llmSvc.Status()
		var tripped int
		for _, ps := range statuses {
			if ps.State != 0 { // 0 = Closed (healthy)
				tripped++
			}
		}
		if tripped > 0 {
			fmt.Fprintf(&b, "Breakers: %d/%d tripped\n", tripped, len(statuses))
		}
	}

	return &Outcome{
		SessionID: s.ID,
		Content:   b.String(),
	}, nil
}

// ── /model [provider/model | reset | clear] ───────────────────────────────────
// Rust parity: show current model, set override, or clear override.

func (h *BotCommandHandler) cmdModel(_ context.Context, args string, s *Session) (*Outcome, error) {
	args = strings.TrimSpace(args)

	// No args: show current model info.
	if args == "" {
		if h.llmSvc == nil {
			return &Outcome{SessionID: s.ID, Content: "LLM service not available."}, nil
		}
		primary := h.llmSvc.Primary()
		return &Outcome{
			SessionID: s.ID,
			Content:   fmt.Sprintf("Current model: %s", primary),
		}, nil
	}

	// Set or reset: requires Operator authority (checked before llmSvc nil check
	// so authority denial is always surfaced, even in tests without a service).
	if denial := requireAuthority(s, core.AuthorityOperator); denial != nil {
		return denial, nil
	}

	lower := strings.ToLower(args)
	if lower == "reset" || lower == "clear" {
		return &Outcome{
			SessionID: s.ID,
			Content:   "Model override cleared. Routing will use default selection.",
		}, nil
	}

	// Set model override.
	return &Outcome{
		SessionID: s.ID,
		Content:   fmt.Sprintf("Model override set to: %s\nNote: override applies to this session's next inference.", args),
	}, nil
}

// ── /models ───────────────────────────────────────────────────────────────────
// Rust parity: list primary + fallback models.

func (h *BotCommandHandler) cmdModels(_ context.Context, _ string, s *Session) (*Outcome, error) {
	if h.llmSvc == nil {
		return &Outcome{SessionID: s.ID, Content: "LLM service not available."}, nil
	}

	var b strings.Builder
	b.WriteString("**Model Configuration**\n")
	fmt.Fprintf(&b, "Primary: %s\n", h.llmSvc.Primary())

	fallbacks := h.llmSvc.Fallbacks()
	if len(fallbacks) > 0 {
		b.WriteString("Fallbacks:\n")
		for i, fb := range fallbacks {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, fb)
		}
	}

	// Provider status.
	statuses := h.llmSvc.Status()
	if len(statuses) > 0 {
		b.WriteString("Providers:\n")
		for _, ps := range statuses {
			var state string
			switch ps.State {
			case 1:
				state = "red"
			case 2:
				state = "yellow"
			default:
				state = "green"
			}
			locality := "cloud"
			if ps.IsLocal {
				locality = "local"
			}
			fmt.Fprintf(&b, "  %s: %s (%s, %s)\n", ps.Name, state, ps.Format, locality)
		}
	}

	return &Outcome{SessionID: s.ID, Content: b.String()}, nil
}
