// Code organization: part of package channel, split from slack.go by responsibility (approval
// buttons, KOP-310) to honor the ~500-line cap.
package channel

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// slackSectionMax is Slack's limit on the text of one section block.
const slackSectionMax = 3000

// slackApprovalBlocks builds the question as one section with Approve and Reject buttons under it.
func slackApprovalBlocks(text, approvalID string) string {
	button := func(label, style, action string, decision ApprovalDecision) map[string]any {
		return map[string]any{
			"type":      "button",
			"text":      map[string]any{"type": "plain_text", "text": label},
			"style":     style,
			"action_id": action,
			"value":     approvalPressData(decision, approvalID),
		}
	}
	blocks := []any{
		slackSection(text),
		map[string]any{
			"type":     "actions",
			"block_id": approvalPressPrefix,
			"elements": []any{
				button(approvalApproveLabel, "primary", approvalActionApprove, ApprovalDecisionApprove),
				button(approvalRejectLabel, "danger", approvalActionReject, ApprovalDecisionDeny),
			},
		},
	}
	out, _ := json.Marshal(blocks)
	return string(out)
}

func slackSection(text string) map[string]any {
	if r := []rune(text); len(r) > slackSectionMax {
		text = string(r[:slackSectionMax-3]) + "..."
	}
	return map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": text}}
}

// sendApprovalQuestion posts the last chunk of an approval question with its buttons.
//
// If Slack refuses the blocks, the chunk is posted as plain text and the refusal is logged. The
// typed answer still decides the request, so a missing button costs a click, never the question.
func (s *SlackAdapter) sendApprovalQuestion(ctx context.Context, channelID, text, threadTS, approvalID string) error {
	_, err := s.api.PostMessageBlocks(ctx, channelID, text, threadTS, slackApprovalBlocks(text, approvalID))
	if err == nil {
		return nil
	}
	log.Warn().Err(err).Str("channel", channelID).
		Msg("slack: approval buttons refused; the question is sent as text and a typed yes or no still answers it")
	_, err = s.api.PostMessage(ctx, channelID, text, threadTS)
	return err
}

// slackBlockActions is the part of a block_actions payload the adapter reads.
type slackBlockActions struct {
	Type string `json:"type"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	Channel struct {
		ID string `json:"id"`
	} `json:"channel"`
	Message struct {
		Text string `json:"text"`
		TS   string `json:"ts"`
	} `json:"message"`
	Actions []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
		ActionTS string `json:"action_ts"`
	} `json:"actions"`
}

// handleInteractive turns a press of an approval button into a buffered inbound event.
//
// THE PRESSER IS user.id FROM THE PAYLOAD. Socket Mode delivers the payload over the connection
// the app token opened, so it comes from Slack. The button value names the request only.
func (s *SlackAdapter) handleInteractive(payload json.RawMessage) slackDropReason {
	var p slackBlockActions
	if err := json.Unmarshal(payload, &p); err != nil {
		return slackDropDecode
	}
	if p.Type != "block_actions" || p.User.ID == "" || p.Channel.ID == "" {
		return slackDropNotMessage
	}
	for _, a := range p.Actions {
		if a.ActionID != approvalActionApprove && a.ActionID != approvalActionReject {
			continue
		}
		decision, token, ok := parseApprovalPressData(a.Value)
		if !ok {
			continue
		}
		if !s.isAllowed(p.Channel.ID, p.User.ID) {
			notifyDeniedSender("slack", p.User.ID)
			return slackDropNotAllowed
		}
		s.mu.Lock()
		s.messageBuffer = appendInboundMessages("slack", s.messageBuffer, InboundMessage{
			// The action_ts is unique to one press, so a redelivered envelope is a duplicate
			// and a second press is a new event that the daemon refuses on its own terms.
			ID:        p.Channel.ID + ":action:" + a.ActionTS,
			Platform:  "slack",
			SenderID:  p.User.ID,
			ChatID:    p.Channel.ID,
			Timestamp: time.Now(),
			ApprovalPress: &ApprovalPress{
				Decision: decision, Token: token,
				MessageRef: p.Message.TS, OriginalText: p.Message.Text,
			},
		})
		s.mu.Unlock()
		return slackAccepted
	}
	return slackDropNotMessage
}

// AnswerApprovalPress shows the outcome of a press. A final outcome replaces the question's
// buttons with the outcome, so nobody presses a stale button. A refusal goes to the presser alone.
func (s *SlackAdapter) AnswerApprovalPress(ctx context.Context, chatID, senderID string, press ApprovalPress, text string, final bool) error {
	formatted := FormatFor("slack").Format(text)
	if !final || press.MessageRef == "" {
		return s.api.PostEphemeral(ctx, chatID, senderID, formatted)
	}
	body := strings.TrimSpace(press.OriginalText + "\n\n" + formatted)
	blocks, _ := json.Marshal([]any{slackSection(body)})
	return s.api.UpdateMessage(ctx, chatID, press.MessageRef, body, string(blocks))
}
