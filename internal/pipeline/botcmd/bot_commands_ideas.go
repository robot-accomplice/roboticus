// Code organization: part of package botcmd. /accept and /reject answer an idea the agent
// proposed unasked (dreaming plan phase 3 item 3).
package botcmd

import (
	"context"
	"strings"

	"kopos/internal/core"
	"kopos/internal/session"
)

// IdeaDecider records the operator's decision on a proposed idea. The id may be the short
// form that the proposal message shows.
type IdeaDecider func(ctx context.Context, id, decision, reason string) error

// AgencyChat groups the hooks behind the operator's agency chat commands. A nil hook makes its
// commands tell the operator that the request cannot be answered from chat.
type AgencyChat struct {
	// IdeaDecider backs /accept and /reject on proposed ideas.
	IdeaDecider IdeaDecider
}

// SetAgencyChat enables the agency chat commands whose hooks are set.
func (h *BotCommandHandler) SetAgencyChat(c AgencyChat) {
	h.ideaDecider = c.IdeaDecider
}

func (h *BotCommandHandler) cmdAccept(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	return h.decideIdea(ctx, args, s, "accepted")
}

func (h *BotCommandHandler) cmdReject(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	return h.decideIdea(ctx, args, s, "rejected")
}

// decideIdea needs operator authority: only the operator answers the agent's proposals.
func (h *BotCommandHandler) decideIdea(ctx context.Context, args string, s *session.Session, decision string) (*Reply, error) {
	if denial := requireAuthority(s, core.AuthorityOperator); denial != nil {
		return denial, nil
	}
	if h.ideaDecider == nil {
		return &Reply{SessionID: s.ID, Content: "Proposals cannot be answered from chat here: no idea store."}, nil
	}
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return &Reply{SessionID: s.ID, Content: "Give the idea id from the proposal, for example /" + strings.TrimSuffix(decision, "ed") + " 1a2b3c4d."}, nil
	}
	reason := strings.TrimSpace(strings.Join(fields[1:], " "))
	if err := h.ideaDecider(ctx, fields[0], decision, reason); err != nil {
		return &Reply{SessionID: s.ID, Content: "The decision was not recorded: " + err.Error()}, nil
	}
	return &Reply{SessionID: s.ID, Content: "Idea " + fields[0] + " " + decision + ". Later ideas take this into account."}, nil
}
