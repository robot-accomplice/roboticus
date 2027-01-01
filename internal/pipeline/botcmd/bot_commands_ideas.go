// Code organization: part of package botcmd. /accept and /reject answer an idea the agent
// proposed unasked (dreaming plan phase 3 item 3).
package botcmd

import (
	"context"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/session"
)

// IdeaDecider records the operator's decision on a proposed idea. The id may be the short
// form that the proposal message shows.
type IdeaDecider func(ctx context.Context, id, decision, reason string) error

// AgencyChat groups the hooks behind the operator's agency chat commands. A nil hook makes its
// commands tell the operator that the request cannot be answered from chat.
type AgencyChat struct {
	// IdeaDecider backs /accept and /reject on proposed ideas.
	IdeaDecider IdeaDecider
	// DecisionAnswerer backs /confirm and /decline on decisions that asked for confirmation.
	DecisionAnswerer AgencyAnswerer
	// GrantAnswerer backs /grant and /deny on the agent's requests to act alone.
	GrantAnswerer AgencyAnswerer
	// RuleAnswerer backs /confirm-rule and /decline-rule on conversational agency-rule proposals.
	RuleAnswerer AgencyAnswerer
}

// SetAgencyChat enables the agency chat commands whose hooks are set.
func (h *BotCommandHandler) SetAgencyChat(c AgencyChat) {
	h.ideaDecider = c.IdeaDecider
	h.decisionAnswerer, h.grantAnswerer, h.ruleAnswerer = c.DecisionAnswerer, c.GrantAnswerer, c.RuleAnswerer
}

func (h *BotCommandHandler) registerAgencyCommands() {
	h.Register("accept", h.cmdAccept)
	h.Register("reject", h.cmdReject)
	h.Register("confirm", h.cmdConfirm)
	h.Register("decline", h.cmdDecline)
	h.Register("grant", h.cmdGrant)
	h.Register("deny", h.cmdDeny)
	h.Register("confirm-rule", h.cmdConfirmRule)
	h.Register("decline-rule", h.cmdDeclineRule)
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
	var id, reason string
	if len(fields) > 0 {
		id = fields[0]
		reason = strings.TrimSpace(strings.Join(fields[1:], " "))
	}
	if err := h.ideaDecider(ctx, id, decision, reason); err != nil {
		// If the user wrote "/reject already handled" without an ID, retry with empty ID and full text as reason.
		if id != "" && strings.Contains(err.Error(), "no row has this id") {
			if retryErr := h.ideaDecider(ctx, "", decision, strings.TrimSpace(args)); retryErr == nil {
				return &Reply{SessionID: s.ID, Content: "Latest pending proposal " + decision + ". Later ideas take this into account."}, nil
			}
		}
		return &Reply{SessionID: s.ID, Content: "The decision was not recorded: " + err.Error()}, nil
	}
	label := "Latest pending proposal"
	if id != "" {
		label = "Idea " + id
	}
	return &Reply{SessionID: s.ID, Content: label + " " + decision + ". Later ideas take this into account."}, nil
}

// AgencyAnswerer records a yes or no on a decision or a grant request and returns a sentence for
// the operator. The id may be the short form a message shows.
type AgencyAnswerer func(ctx context.Context, id string, yes bool, reason string) (string, error)

func (h *BotCommandHandler) cmdConfirm(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	return h.answerAgency(ctx, args, s, h.decisionAnswerer, true, "confirm")
}

func (h *BotCommandHandler) cmdDecline(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	return h.answerAgency(ctx, args, s, h.decisionAnswerer, false, "decline")
}

func (h *BotCommandHandler) cmdGrant(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	return h.answerAgency(ctx, args, s, h.grantAnswerer, true, "grant")
}

func (h *BotCommandHandler) cmdDeny(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	return h.answerAgency(ctx, args, s, h.grantAnswerer, false, "deny")
}

func (h *BotCommandHandler) cmdConfirmRule(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	return h.answerAgency(ctx, args, s, h.ruleAnswerer, true, "confirm-rule")
}

func (h *BotCommandHandler) cmdDeclineRule(ctx context.Context, args string, s *session.Session) (*Reply, error) {
	return h.answerAgency(ctx, args, s, h.ruleAnswerer, false, "decline-rule")
}

// answerAgency needs operator authority: only the operator answers the agent's requests.
func (h *BotCommandHandler) answerAgency(ctx context.Context, args string, s *session.Session, fn AgencyAnswerer, yes bool, verb string) (*Reply, error) {
	if denial := requireAuthority(s, core.AuthorityOperator); denial != nil {
		return denial, nil
	}
	if fn == nil {
		return &Reply{SessionID: s.ID, Content: "Agency requests cannot be answered from chat here."}, nil
	}
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return &Reply{SessionID: s.ID, Content: "Give the id from the message, for example /" + verb + " 1a2b3c4d."}, nil
	}
	text, err := fn(ctx, fields[0], yes, strings.Join(fields[1:], " "))
	if err != nil {
		return &Reply{SessionID: s.ID, Content: "Not recorded: " + err.Error()}, nil
	}
	return &Reply{SessionID: s.ID, Content: text}, nil
}
