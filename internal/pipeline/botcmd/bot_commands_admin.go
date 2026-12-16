// Code organization: part of package pipeline, split from bot_commands.go (~500-line cap).
package botcmd

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"kopos/internal/core"
	"kopos/internal/session"
	"kopos/internal/textutil"
)

// ── /breaker [reset [provider]] ───────────────────────────────────────────────
// Rust parity: show circuit breaker status, optionally reset.

func (h *BotCommandHandler) cmdBreaker(_ context.Context, args string, s *session.Session) (*Reply, error) {
	args = strings.TrimSpace(args)
	parts := strings.Fields(args)

	// Reset operation: requires Operator authority (checked before llmSvc nil).
	if len(parts) > 0 && strings.ToLower(parts[0]) == "reset" {
		if denial := requireAuthority(s, core.AuthorityOperator); denial != nil {
			return denial, nil
		}
		if h.llmSvc == nil {
			return &Reply{SessionID: s.ID, Content: "LLM service not available."}, nil
		}

		if len(parts) > 1 {
			// Reset specific provider.
			provider := parts[1]
			if err := h.llmSvc.ResetBreaker(provider); err != nil {
				return &Reply{SessionID: s.ID, Content: fmt.Sprintf("Failed to reset breaker for %s: %v", provider, err)}, nil
			}
			return &Reply{SessionID: s.ID, Content: fmt.Sprintf("Circuit breaker reset for provider: %s", provider)}, nil
		}

		// Reset all.
		registry := h.llmSvc.Breakers()
		count := registry.ResetAll()
		return &Reply{SessionID: s.ID, Content: fmt.Sprintf("Reset %d circuit breaker(s).", count)}, nil
	}

	// No args: show status.
	if h.llmSvc == nil {
		return &Reply{SessionID: s.ID, Content: "LLM service not available."}, nil
	}
	statuses := h.llmSvc.Status()
	if len(statuses) == 0 {
		return &Reply{SessionID: s.ID, Content: "No providers configured."}, nil
	}

	var b strings.Builder
	b.WriteString("**Circuit Breaker Status**\n")
	for _, ps := range statuses {
		var indicator, state string
		switch ps.State {
		case 1:
			indicator = core.StatusOpen
			state = "open"
		case 2:
			indicator = core.StatusHalfOpen
			state = "half-open"
		default:
			indicator = core.StatusClosed
			state = "closed"
		}
		fmt.Fprintf(&b, "%s %s: %s\n", indicator, ps.Name, state)
	}
	b.WriteString("\nUse `/breaker reset` to reset all or `/breaker reset <provider>` for one.")

	return &Reply{SessionID: s.ID, Content: b.String()}, nil
}

// ── /retry ────────────────────────────────────────────────────────────────────
// Rust parity: replay the last assistant response.

func (h *BotCommandHandler) cmdRetry(_ context.Context, _ string, s *session.Session) (*Reply, error) {
	last := s.LastAssistantContent()
	if last == "" {
		return &Reply{
			SessionID: s.ID,
			Content:   "No previous response to replay in this session.",
		}, nil
	}
	return &Reply{
		SessionID: s.ID,
		Content:   last,
	}, nil
}

// ── /tools ────────────────────────────────────────────────────────────────────

func (h *BotCommandHandler) cmdTools(_ context.Context, _ string, s *session.Session) (*Reply, error) {
	if h.toolNames == nil {
		return &Reply{SessionID: s.ID, Content: "The tool list is not available on this channel."}, nil
	}
	names := h.toolNames()
	sort.Strings(names)
	if len(names) == 0 {
		return &Reply{SessionID: s.ID, Content: "No tools are available."}, nil
	}
	return &Reply{SessionID: s.ID, Content: fmt.Sprintf("Tools (%d):\n%s", len(names), strings.Join(names, "\n"))}, nil
}

// ── /skills ───────────────────────────────────────────────────────────────────

func (h *BotCommandHandler) cmdSkills(ctx context.Context, _ string, s *session.Session) (*Reply, error) {
	if h.store == nil {
		return &Reply{SessionID: s.ID, Content: "The skill list is not available: no store."}, nil
	}
	rows, err := h.store.QueryContext(ctx, `SELECT name, enabled FROM skills ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var on, off []string
	for rows.Next() {
		var name string
		var enabled bool
		if err := rows.Scan(&name, &enabled); err != nil {
			return nil, fmt.Errorf("skills: %w", err)
		}
		if enabled {
			on = append(on, name)
		} else {
			off = append(off, name)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	if len(on)+len(off) == 0 {
		return &Reply{SessionID: s.ID, Content: "No skills are installed."}, nil
	}
	b := fmt.Sprintf("Skills enabled (%d):\n%s", len(on), strings.Join(on, "\n"))
	if len(off) > 0 {
		b += fmt.Sprintf("\n\nDisabled (%d):\n%s", len(off), strings.Join(off, "\n"))
	}
	return &Reply{SessionID: s.ID, Content: b}, nil
}

// ── /whoami ───────────────────────────────────────────────────────────────────

func cmdWhoami(_ context.Context, _ string, s *session.Session) (*Reply, error) {
	return &Reply{
		SessionID: s.ID,
		Content:   fmt.Sprintf("Session: %s\nAgent: %s\nChannel: %s", s.ID, s.AgentName, s.Channel),
	}, nil
}

// ── /clear ────────────────────────────────────────────────────────────────────

func (h *BotCommandHandler) cmdClear(ctx context.Context, _ string, s *session.Session) (*Reply, error) {
	// Real /clear: archive the current active session so the NEXT message in this scope
	// resolves to a FRESH session. resolveSession selects the scope's status='active'
	// session; archiving the current one leaves none, forcing createSessionWithScope to
	// mint a new session with empty context. Archiving also fires the OnSessionArchived
	// hooks, which evict this session's prefix-cache boundary key (daemon eviction path).
	// Previously this returned the same session ID and archived nothing, so /clear cleared
	// nothing — the next turn kept every prior message (the recall-loop's amplifier).
	if h.store == nil {
		return &Reply{SessionID: s.ID, Content: "Cannot clear: session store unavailable."}, nil
	}
	if err := h.store.ArchiveSession(ctx, s.ID); err != nil {
		return nil, fmt.Errorf("clear: archive session: %w", err)
	}
	return &Reply{
		SessionID: s.ID,
		Content:   "Context cleared. Starting fresh.",
	}, nil
}

// ── /memory ───────────────────────────────────────────────────────────────────

func (h *BotCommandHandler) cmdMemory(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	if args == "" {
		return &Reply{
			SessionID: s.ID,
			Content:   "Memory commands: /memory search <query>, /memory stats",
		}, nil
	}

	if h.store == nil {
		return &Reply{
			SessionID: s.ID,
			Content:   "Memory subsystem unavailable (no database connection).",
		}, nil
	}

	parts := strings.SplitN(args, " ", 2)
	subCmd := strings.ToLower(parts[0])

	switch subCmd {
	case "stats":
		return h.cmdMemoryStats(ctx, s)
	case "search":
		if len(parts) < 2 || strings.TrimSpace(parts[1]) == "" {
			return &Reply{
				SessionID: s.ID,
				Content:   "Usage: /memory search <query>",
			}, nil
		}
		return h.cmdMemorySearch(ctx, parts[1], s)
	default:
		return &Reply{
			SessionID: s.ID,
			Content:   fmt.Sprintf("Unknown memory subcommand %q. Available: search, stats", subCmd),
		}, nil
	}
}

func (h *BotCommandHandler) cmdMemoryStats(ctx context.Context, s *session.Session) (*Reply, error) {
	tables := []struct {
		name  string
		query string
	}{
		{"working_memory", "SELECT COUNT(*) FROM working_memory"},
		{"episodic_memory", "SELECT COUNT(*) FROM episodic_memory"},
		{"semantic_memory", "SELECT COUNT(*) FROM semantic_memory"},
		{"procedural_memory", "SELECT COUNT(*) FROM procedural_memory"},
		{"relationship_memory", "SELECT COUNT(*) FROM relationship_memory"},
	}

	var b strings.Builder
	b.WriteString("Memory Statistics:\n")
	for _, t := range tables {
		var count int64
		row := h.store.QueryRowContext(ctx, t.query)
		if err := row.Scan(&count); err != nil {
			fmt.Fprintf(&b, "  %s: error (%v)\n", t.name, err)
			continue
		}
		fmt.Fprintf(&b, "  %s: %d entries\n", t.name, count)
	}

	return &Reply{
		SessionID: s.ID,
		Content:   b.String(),
	}, nil
}

func (h *BotCommandHandler) cmdMemorySearch(ctx context.Context, query string, s *session.Session) (*Reply, error) {
	pattern := "%" + query + "%"
	var b strings.Builder
	fmt.Fprintf(&b, "Memory search results for %q:\n", query)

	// Search episodic memory.
	rows, err := h.store.QueryContext(ctx,
		`SELECT content FROM episodic_memory WHERE content LIKE ? LIMIT 5`, pattern)
	if err == nil {
		var found int
		for rows.Next() {
			var content string
			if err := rows.Scan(&content); err != nil {
				continue
			}
			found++
			if len(content) > 120 {
				content = textutil.TruncateBytes(content, 120) + "..."
			}
			fmt.Fprintf(&b, "\n[episodic %d] %s", found, content)
		}
		_ = rows.Close()
		if found == 0 {
			b.WriteString("\n  (no episodic matches)")
		}
	}

	// Search semantic memory.
	rows, err = h.store.QueryContext(ctx,
		`SELECT category, key, value FROM semantic_memory WHERE value LIKE ? OR key LIKE ? LIMIT 5`, pattern, pattern)
	if err == nil {
		var found int
		for rows.Next() {
			var cat, key, val string
			if err := rows.Scan(&cat, &key, &val); err != nil {
				continue
			}
			found++
			if len(val) > 80 {
				val = textutil.TruncateBytes(val, 80) + "..."
			}
			fmt.Fprintf(&b, "\n[semantic %d] %s/%s: %s", found, cat, key, val)
		}
		_ = rows.Close()
		if found == 0 {
			b.WriteString("\n  (no semantic matches)")
		}
	}

	return &Reply{
		SessionID: s.ID,
		Content:   b.String(),
	}, nil
}
