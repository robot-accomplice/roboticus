// Code organization: part of package botcmd, split from bot_commands.go (~500-line cap):
// /model and /models interactive command handlers.
package botcmd

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/session"
)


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
			"`roboticus config set models.primary <provider/model>`.",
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
