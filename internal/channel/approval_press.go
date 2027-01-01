package channel

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

// approval_press.go: the Approve and Reject buttons on an approval question (KOP-310).
//
// THE CONNECTOR PARSES, THE DAEMON DECIDES. This is the same split ParseApprovalDecision uses for
// a typed answer. A connector turns a button press into an ApprovalPress with the platform's own
// user id and hands it on. It checks no authority and writes no decision.

// ApprovalPress is one press of an Approve or Reject button, as the platform reported it.
//
// The sender comes from the platform event (Slack user.id, Telegram from.id), never from the
// button. The button carries only Token, so a forged or copied button names a request and
// nothing else: who pressed it is still the platform's answer.
type ApprovalPress struct {
	Decision ApprovalDecision
	// Token names the request. See ApprovalPressToken.
	Token string
	// MessageRef is the platform's handle on the message that holds the buttons: the Slack
	// message ts, or the Telegram message id. The connector uses it to show the outcome.
	MessageRef string
	// CallbackID is the Telegram callback query id, which must be answered. Empty on Slack.
	CallbackID string
	// OriginalText is the question text, so the outcome can be shown under it.
	OriginalText string
}

// ApprovalPressAnswerer is implemented by a connector that shows approval buttons. The daemon calls
// it once per press with the text to show.
//
// final is true when the request is now decided: the connector replaces the buttons with the
// outcome, so nobody presses a stale button. final is false for a refusal: only the presser is
// told, and the buttons stay for the operator.
type ApprovalPressAnswerer interface {
	AnswerApprovalPress(ctx context.Context, chatID, senderID string, press ApprovalPress, text string, final bool) error
}

// approvalTokenLen is the number of base64url characters a token keeps: 132 bits of a SHA-256.
// A collision between two waiting requests is not a practical event at that width.
const approvalTokenLen = 22

// ApprovalPressToken derives the short name a button carries for an approval request.
//
// WHY NOT THE REQUEST ID. Telegram limits callback data to 64 bytes, and an id is a session id and
// a call id joined, which does not fit. A token derived from the id needs no stored column, so the
// name of a request has one source of truth: the id. The daemon finds the request by deriving the
// token of each waiting row.
//
// The token is not a secret. Authority comes from the platform-verified presser, never from
// holding the token.
func ApprovalPressToken(approvalID string) string {
	sum := sha256.Sum256([]byte(approvalID))
	return base64.RawURLEncoding.EncodeToString(sum[:])[:approvalTokenLen]
}

// approvalPressPrefix starts every button value this engine writes, so a press on some other
// app's button in the same chat is never read as a decision.
const approvalPressPrefix = "roboticus-approval"

// Button actions. They are also the Slack action_id values.
const (
	approvalActionApprove = approvalPressPrefix + ":approve"
	approvalActionReject  = approvalPressPrefix + ":reject"
)

// approvalPressData is the value a button carries: "<action>:<token>". It is at most 45 bytes, inside
// Telegram's 64-byte callback data limit.
func approvalPressData(decision ApprovalDecision, approvalID string) string {
	action := approvalActionApprove
	if decision == ApprovalDecisionDeny {
		action = approvalActionReject
	}
	return action + ":" + ApprovalPressToken(approvalID)
}

// parseApprovalPressData reads a button value. ok is false for any value this engine did not
// write, and the press is then not an approval decision.
func parseApprovalPressData(data string) (ApprovalDecision, string, bool) {
	action, token, ok := cutLast(strings.TrimSpace(data), ":")
	if !ok || len(token) != approvalTokenLen {
		return ApprovalDecisionNone, "", false
	}
	switch action {
	case approvalActionApprove:
		return ApprovalDecisionApprove, token, true
	case approvalActionReject:
		return ApprovalDecisionDeny, token, true
	}
	return ApprovalDecisionNone, "", false
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return "", "", false
	}
	return s[:i], s[i+len(sep):], true
}

// Button labels. One place, so Slack and Telegram show the same words.
const (
	approvalApproveLabel = "Approve"
	approvalRejectLabel  = "Reject"
)
