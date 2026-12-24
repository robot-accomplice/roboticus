package botcmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/session"
	"kopos/internal/version"
)

// Reply is the result of a bot command. The pipeline turns it into a pipeline.Outcome.
type Reply struct {
	SessionID string
	Content   string
}

// CommandFunc handles a bot command. Args is everything after the command name.
type CommandFunc func(ctx context.Context, args string, s *session.Session) (*Reply, error)

// BotCommandHandler manages /command handlers that bypass LLM inference.
// Rust parity: all in-chat slash commands flow through a single handler
// with authority gating and @bot_name stripping.
type BotCommandHandler struct {
	commands map[string]CommandFunc
	store    *db.Store
	llmSvc   *llm.Service
	// embeddings reports the active embedder tier (semantic vs n-gram fallback)
	// for /status truth-telling. Optional: nil-safe (a nil client reports the
	// fallback floor, which is the honest degraded state). Wired by the pipeline
	// after construction so the constructor signature stays stable for tests.
	embeddings *llm.EmbeddingClient
	// startTime anchors the uptime shown in /status. Captured at handler
	// construction, which the daemon performs during boot (daemon_init), so it
	// tracks process start within startup latency.
	startTime time.Time
	// toolNames lists the tools the agent can use, for /tools. nil when the pipeline has no tool
	// inventory; /tools then says so.
	toolNames func() []string
	// ideaDecider records /accept and /reject on proposed ideas. nil = the commands say so.
	ideaDecider IdeaDecider
	// decisionAnswerer, grantAnswerer and ruleAnswerer back /confirm, /decline, /grant, /deny, /confirm-rule and /decline-rule.
	decisionAnswerer, grantAnswerer, ruleAnswerer AgencyAnswerer
	// turnBackupRoot overrides the base dir for /backups and /undo (defaults to tools.DefaultTurnBackupRoot()).
	turnBackupRoot string
}

// NewBotCommandHandler creates a handler with built-in commands registered.
func NewBotCommandHandler(llmSvc *llm.Service, store *db.Store) *BotCommandHandler {
	h := &BotCommandHandler{
		commands:  make(map[string]CommandFunc),
		store:     store,
		llmSvc:    llmSvc,
		startTime: time.Now(),
	}
	// Commands matching the Rust implementation + Go-only additions.
	h.Register("help", h.cmdHelp)
	h.Register("status", h.cmdStatus)
	h.Register("model", h.cmdModel)     // Rust parity
	h.Register("models", h.cmdModels)   // Rust parity
	h.Register("breaker", h.cmdBreaker) // Rust parity
	h.Register("retry", h.cmdRetry)     // Rust parity
	h.Register("tools", h.cmdTools)
	h.Register("skills", h.cmdSkills)
	h.Register("memory", h.cmdMemory)
	h.Register("whoami", cmdWhoami)
	h.Register("clear", h.cmdClear)
	h.Register("backups", h.cmdBackups)
	h.Register("undo", h.cmdUndo)
	h.Register("restore", h.cmdUndo)
	h.registerAgencyCommands()
	return h
}

// Register adds a command handler.
// SetEmbeddings gives /status the embedder, so that it can report the active tier.
func (h *BotCommandHandler) SetEmbeddings(c *llm.EmbeddingClient) {
	h.embeddings = c
}

// SetToolNames gives /tools the tool inventory.
func (h *BotCommandHandler) SetToolNames(f func() []string) {
	h.toolNames = f
}

func (h *BotCommandHandler) Register(name string, fn CommandFunc) {
	h.commands[strings.ToLower(name)] = fn
}

// TryHandle attempts to handle content as a bot command.
// Returns (result, true) if matched, (nil, false) if not a command.
func (h *BotCommandHandler) TryHandle(ctx context.Context, content string, s *session.Session) (*Reply, bool) {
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

	result, err := fn(ctx, args, s)
	if err != nil {
		return &Reply{
			SessionID: s.ID,
			Content:   fmt.Sprintf("Command error: %v", err),
		}, true
	}
	return result, true
}

// requireAuthority returns a denial Reply if the session's authority is below
// the required level. Returns nil if authority is sufficient.
func requireAuthority(s *session.Session, required core.AuthorityLevel) *Reply {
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
	return &Reply{
		SessionID: s.ID,
		Content:   fmt.Sprintf("This command requires %s authority.", levelName),
	}
}

// ── /help ─────────────────────────────────────────────────────────────────────

func (h *BotCommandHandler) cmdHelp(_ context.Context, _ string, s *session.Session) (*Reply, error) {
	return &Reply{
		SessionID: s.ID,
		Content: fmt.Sprintf("%s can help with:\n"+
			"- General conversation and reasoning\n"+
			"- File operations and code tasks\n"+
			"- Web search and information retrieval\n"+
			"- Scheduling and reminders\n"+
			"- Financial operations\n\n"+
			"Commands:\n"+
			"  /help     : this message\n"+
			"  /status   : operational status\n"+
			"  /model    : show the current model\n"+
			"  /models   : list available models\n"+
			"  /breaker  : circuit breaker status\n"+
			"  /retry    : replay last response\n"+
			"  /memory   : search/stats\n"+
			"  /tools    : available tools\n"+
			"  /skills   : available skills\n"+
			"  /whoami   : your identity\n"+
			"  /accept   : accept a proposed idea (operator)\n"+
			"  /reject   : reject a proposed idea, with a reason (operator)\n"+
			"  /confirm  : run an agency task that asked for confirmation (operator)\n"+
			"  /decline  : decline an agency task that asked for confirmation (operator)\n"+
			"  /grant    : let the agent do one kind of task alone (operator)\n"+
			"  /deny     : keep one kind of task asking for confirmation (operator)\n"+
			"  /clear    : clear context", s.AgentName),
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

// writeStatusSection emits one grouped section line as clean CommonMark: a BOLD
// section header followed by its value. Centralising the shape keeps cmdStatus
// declarative, and CommonMark (not terminal box-drawing rails like "─ Model ──")
// lets the one centralized per-channel formatter render it correctly everywhere —
// the rails rendered as literal dashes on Telegram.
func writeStatusSection(b *strings.Builder, name, value string) {
	// The operator's ask (reported 3x): a heading on its own line, then the section's
	// facts as a bulleted list below it, not heading+value crammed on one line. Every
	// section's value is already " · "-joined, so splitting on that separator is the
	// systemic fix.
	fmt.Fprintf(b, "\n**%s**\n", name)
	for _, fact := range strings.Split(value, " · ") {
		fact = strings.TrimSpace(fact)
		if fact == "" {
			continue
		}
		fmt.Fprintf(b, "- %s\n", fact)
	}
}

// cleanExecModelName renders a runtime final_model for display. The bundled runtime
// records the absolute GGUF path as the model, which reads as an ugly
// "provider//home/.../model.gguf" once the provider is prefixed. For a path (absolute
// or *.gguf) show just the basename without the .gguf extension; a plain model id
// (e.g. "deepseek-chat", "phi4") passes through unchanged.
func cleanExecModelName(model string) string {
	if !strings.HasPrefix(model, "/") && !strings.HasSuffix(strings.ToLower(model), ".gguf") {
		return model
	}
	base := model
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	if strings.HasSuffix(strings.ToLower(base), ".gguf") {
		base = base[:len(base)-len(".gguf")]
	}
	return base
}

// formatUptime renders a duration in the compact "2h14m" / "3d4h" shape used in
// the status header. Sub-minute uptimes report seconds so a just-booted agent
// still shows a non-empty, honest value.
func formatUptime(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	days := int(d / (24 * time.Hour))
	hours := int(d/time.Hour) % 24
	mins := int(d/time.Minute) % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

// breakerHealthLine summarises provider circuit health for /status. It ALWAYS
// reports the closed/total ratio (not just when something is tripped, which
// hid a fully-healthy fleet behind silence) and names every tripped provider
// with its state so a degraded route is attributable, not just counted.
func breakerHealthLine(statuses []llm.ProviderStatus) string {
	if len(statuses) == 0 {
		return "no providers configured"
	}
	var tripped []string
	for _, ps := range statuses {
		if ps.State != llm.CircuitClosed {
			st := "OPEN"
			if ps.State == llm.CircuitHalfOpen {
				st = "HALF-OPEN"
			}
			tripped = append(tripped, fmt.Sprintf("%s %s", ps.Name, st))
		}
	}
	closed := len(statuses) - len(tripped)
	line := fmt.Sprintf("breakers %d/%d closed", closed, len(statuses))
	if len(tripped) > 0 {
		line += ": " + strings.Join(tripped, ", ")
	}
	return line
}

// memoryTierLine reports per-tier counts with an active/stale split for the
// tiers that track lifecycle state (episodic, semantic via memory_state).
// working_memory has no staleness column in the schema, so it reports a bare
// count — surfacing the structural difference rather than faking a split.
func (h *BotCommandHandler) memoryTierLine(ctx context.Context) string {
	working := h.countRow(ctx, `SELECT COUNT(*) FROM working_memory`)
	epiActive := h.countRow(ctx, `SELECT COUNT(*) FROM episodic_memory WHERE memory_state = 'active'`)
	epiStale := h.countRow(ctx, `SELECT COUNT(*) FROM episodic_memory WHERE memory_state != 'active'`)
	semActive := h.countRow(ctx, `SELECT COUNT(*) FROM semantic_memory WHERE memory_state = 'active'`)
	semStale := h.countRow(ctx, `SELECT COUNT(*) FROM semantic_memory WHERE memory_state != 'active'`)
	return fmt.Sprintf("working %d · episodic %d (%d stale) · semantic %d (%d stale)",
		working, epiActive, epiStale, semActive, semStale)
}

// countRow runs a single COUNT(*) query and returns the count, or 0 on error.
func (h *BotCommandHandler) countRow(ctx context.Context, query string) int {
	var n int
	_ = h.store.QueryRowContext(ctx, query).Scan(&n)
	return n
}

// chatBackendDisplay renders the active bundled chat-host offload backend for /status.
func chatBackendDisplay(backend string) string {
	switch backend {
	case "vulkan-gpu":
		return "GPU (Vulkan)"
	case "metal":
		return "GPU (Metal)"
	case "cpu":
		return "CPU"
	default:
		return backend
	}
}

func (h *BotCommandHandler) cmdStatus(ctx context.Context, _ string, s *session.Session) (*Reply, error) {
	var b strings.Builder

	// ── Header: identity, liveness, build, uptime ─────────────────────────────
	fmt.Fprintf(&b, "**%s** ✅ online · v%s · up %s\n",
		s.AgentName, version.Version, formatUptime(time.Since(h.startTime)))

	// ── Model: configured primary and the model actually executing the route ──
	// They diverge when a live model swap repointed the route but not the
	// configured identity (F10), or on a local-first box where a configured cloud
	// primary is unreachable and turns run on the bundled local route — reporting
	// only one misrepresents the other (status once showed deepseek while the
	// live route was bundled-llama.cpp/<gguf>).
	if h.llmSvc != nil {
		modelLine := fmt.Sprintf("%s (configured)", h.llmSvc.Primary())
		if execProvider, execModel := latestExecutedModel(ctx, h.store); execModel != "" {
			execModel = cleanExecModelName(execModel)
			executing := execModel
			if execProvider != "" {
				executing = execProvider + "/" + execModel
			}
			modelLine = fmt.Sprintf("%s (executing) · %s (configured)", executing, h.llmSvc.Primary())
		}
		writeStatusSection(&b, "Model", modelLine)
		// The live chat-host offload backend (which bundled binary actually served:
		// GPU/Vulkan, Metal, or CPU), published by the daemon when the sidecar serves.
		// Empty until the bundled host reports, so an absent line means no bundled host.
		if backend := h.llmSvc.ChatHostBackend(); backend != "" {
			writeStatusSection(&b, "Chat offload", chatBackendDisplay(backend))
		}
	}

	// ── Memory: per-tier counts with active/stale split ───────────────────────
	if h.store != nil {
		writeStatusSection(&b, "Memory", h.memoryTierLine(ctx))
	}

	// ── Health: circuit breakers (always shown), embedder tier, skills ────────
	var healthParts []string
	if h.llmSvc != nil {
		healthParts = append(healthParts, breakerHealthLine(h.llmSvc.Status()))
	}
	// Embedder tier: semantic (real provider) vs n-gram fallback. A nil client
	// reports the fallback floor — the honest degraded state, not a hidden one.
	healthParts = append(healthParts, fmt.Sprintf("embedder %s", h.embeddings.Mode()))
	if h.store != nil {
		var skillsEnabled, skillsTotal int
		if rows, err := h.store.QueryContext(ctx, `SELECT enabled FROM skills`); err == nil {
			for rows.Next() {
				var enabled bool
				if rows.Scan(&enabled) == nil {
					skillsTotal++
					if enabled {
						skillsEnabled++
					}
				}
			}
			_ = rows.Close()
			if skillsTotal > 0 {
				healthParts = append(healthParts, fmt.Sprintf("skills %d/%d", skillsEnabled, skillsTotal))
			}
		}
	}
	if len(healthParts) > 0 {
		writeStatusSection(&b, "Health", strings.Join(healthParts, " · "))
	}

	// ── Activity: sessions, cron, delegations, wallet ─────────────────────────
	if h.store != nil {
		var activityParts []string

		sessions := h.countRow(ctx, `SELECT COUNT(*) FROM sessions WHERE status = 'active'`)
		activityParts = append(activityParts, fmt.Sprintf("sessions %d", sessions))

		if cs, err := cronStatusCounts(ctx, h.store); err == nil {
			activityParts = append(activityParts,
				fmt.Sprintf("cron %d ran/24h (%d failed)", cs.Ran24h, cs.Failed24h))
		}

		// Delegation health: planned (every delegation recorded) vs completed.
		// A large planned/completed gap surfaces stuck or never-dispatched
		// sub-agent work that a bare success count would hide.
		planned := h.countRow(ctx, `SELECT COUNT(*) FROM agent_delegation_outcomes`)
		completed := h.countRow(ctx, `SELECT COUNT(*) FROM agent_delegation_outcomes WHERE status = 'completed'`)
		if planned > 0 {
			activityParts = append(activityParts,
				fmt.Sprintf("delegations %d planned/%d completed", planned, completed))
		}

		var balance string
		if err := h.store.QueryRowContext(ctx,
			`SELECT printf('%.2f', COALESCE(usdc_balance, 0.0)) FROM treasury_state
			 ORDER BY updated_at DESC LIMIT 1`).Scan(&balance); err == nil {
			activityParts = append(activityParts, fmt.Sprintf("wallet $%s", balance))
		}

		writeStatusSection(&b, "Activity", strings.Join(activityParts, " · "))
	}

	return &Reply{
		SessionID: s.ID,
		Content:   strings.TrimRight(b.String(), "\n"),
	}, nil
}

// ── /model [provider/model | reset | clear] ───────────────────────────────────
// Rust parity: show current model, set override, or clear override.

func (h *BotCommandHandler) cmdModel(_ context.Context, args string, s *session.Session) (*Reply, error) {
	args = strings.TrimSpace(args)

	// No args: show current model info.
	if args == "" {
		if h.llmSvc == nil {
			return &Reply{SessionID: s.ID, Content: "LLM service not available."}, nil
		}
		primary := h.llmSvc.Primary()
		return &Reply{
			SessionID: s.ID,
			Content:   fmt.Sprintf("Current model: %s", primary),
		}, nil
	}

	// Set or reset: requires Operator authority (checked before llmSvc nil check
	// so authority denial is always surfaced, even in tests without a service).
	if denial := requireAuthority(s, core.AuthorityOperator); denial != nil {
		return denial, nil
	}

	// No session model override exists, so a reply that said one was set or cleared was false.
	return &Reply{
		SessionID: s.ID,
		Content: "The model cannot be changed from chat. Change models.primary in Settings, or run " +
			"`kopos config set models.primary <provider/model>`.",
	}, nil
}

// ── /models ───────────────────────────────────────────────────────────────────
// Rust parity: list primary + fallback models.

func (h *BotCommandHandler) cmdModels(_ context.Context, _ string, s *session.Session) (*Reply, error) {
	if h.llmSvc == nil {
		return &Reply{SessionID: s.ID, Content: "LLM service not available."}, nil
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

	return &Reply{SessionID: s.ID, Content: b.String()}, nil
}
