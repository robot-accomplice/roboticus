package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/slackapi"
)

// SlackWriter is the Slack Web API surface the Slack write tools use. *slackapi.Client satisfies
// it; tests substitute a fake.
type SlackWriter interface {
	PostMessage(ctx context.Context, channel, text, threadTS string) (slackapi.Posted, error)
	AddReaction(ctx context.Context, channel, ts, name string) error
	JoinConversation(ctx context.Context, channel string) (slackapi.Conversation, error)
	OpenDM(ctx context.Context, users []string) (string, error)
}

// Slack write tool names.
const (
	ToolSlackPostMessage = "slack_post_message"
	ToolSlackAddReaction = "slack_add_reaction"
	ToolSlackJoinChannel = "slack_join_channel"
	ToolSlackOpenDM      = "slack_open_dm"
)

// SlackWriteTools are the Slack tools other people can see: a post or a reaction speaks for the
// EA. They are RiskDangerous, on the approval gate (appendSlackGatedTools), and refuse without a
// confirmed approval. slack_join_channel and slack_open_dm are not here: joining a public channel
// or opening a DM sends nothing, so they are RiskCaution.
var SlackWriteTools = []string{ToolSlackPostMessage, ToolSlackAddReaction}

// slackMaxDMUsers is the most users conversations.open accepts for one group DM.
const slackMaxDMUsers = 8

const slackNotApproved = "This Slack action was not approved by a person, so nothing was posted. Slack posts and reactions run only through the approval gate."

// NewSlackWriteTools returns the Slack write tools. All four work with a bot token and with a
// user token, so both modes register all four.
func NewSlackWriteTools(client SlackWriter) []Tool {
	return []Tool{
		&SlackPostMessageTool{client}, &SlackAddReactionTool{client},
		&SlackJoinChannelTool{client}, &SlackOpenDMTool{client},
	}
}

// slackWriteApproved is the approval gate check. The agent loop sets ConsentConfirmed only when
// approvals are enabled and a person cleared THIS call. With approvals disabled the loop warns and
// proceeds, so a post on that path would speak for the EA with no human decision: refuse instead.
func slackWriteApproved(tctx *Context) bool { return tctx != nil && tctx.ConsentConfirmed }

// slackWriteRecord is the tool_calls-ledger record of a Slack write. The RCA needs the channel and
// the message ts to find the post in Slack and tie it to this call.
type slackWriteRecord struct {
	Action   string `json:"action"`
	Channel  string `json:"channel"`
	TS       string `json:"ts,omitempty"`
	ThreadTS string `json:"thread_ts,omitempty"`
	Reaction string `json:"reaction,omitempty"`
	Users    string `json:"users,omitempty"`
}

func slackWritten(summary string, rec slackWriteRecord) (*Result, error) {
	meta, err := json.Marshal(rec)
	if err != nil {
		return nil, fmt.Errorf("encode slack write record: %w", err)
	}
	return &Result{Output: summary, Metadata: meta, Source: "builtin", Outcome: OutcomeSuccess}, nil
}

func slackFailed(msg string) (*Result, error) {
	return &Result{Output: msg, Source: "builtin", Outcome: OutcomeFailed}, nil
}

// SlackPostMessageTool posts a message as the EA.
type SlackPostMessageTool struct{ c SlackWriter }

func (t *SlackPostMessageTool) Name() string    { return ToolSlackPostMessage }
func (t *SlackPostMessageTool) Risk() RiskLevel { return RiskDangerous }
func (t *SlackPostMessageTool) Description() string {
	return "Post a message as the EA in one Slack conversation. Set thread_ts to reply in a thread. A person must approve each post. The text is sent as plain text: <, > and & are escaped, so mentions such as @channel or <@U123> do not notify anyone."
}
func (t *SlackPostMessageTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"channel":{"type":"string","description":"Conversation id, for example C0123ABCD or a DM id from slack_open_dm"},"text":{"type":"string","description":"Message text"},"thread_ts":{"type":"string","description":"ts of the thread parent, to reply in that thread"}},"required":["channel","text"]}`)
}

func (t *SlackPostMessageTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Channel  string `json:"channel"`
		Text     string `json:"text"`
		ThreadTS string `json:"thread_ts"`
	}
	if err := decodeSlackParams(params, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Channel) == "" || strings.TrimSpace(args.Text) == "" {
		return slackFailed("channel and text are required")
	}
	if !slackWriteApproved(tctx) {
		return slackFailed(slackNotApproved)
	}
	posted, err := t.c.PostMessage(ctx, args.Channel, slackapi.Escape(args.Text), args.ThreadTS)
	if err != nil {
		return slackCallFailed("chat.postMessage", err)
	}
	return slackWritten(fmt.Sprintf("Posted to %s (ts %s).", posted.Channel, posted.TS), slackWriteRecord{
		Action: "post_message", Channel: posted.Channel, TS: posted.TS, ThreadTS: args.ThreadTS,
	})
}

// SlackAddReactionTool adds an emoji reaction as the EA.
type SlackAddReactionTool struct{ c SlackWriter }

func (t *SlackAddReactionTool) Name() string    { return ToolSlackAddReaction }
func (t *SlackAddReactionTool) Risk() RiskLevel { return RiskDangerous }
func (t *SlackAddReactionTool) Description() string {
	return "Add an emoji reaction as the EA to one Slack message. name is the emoji name without colons, for example thumbsup. A person must approve each reaction."
}
func (t *SlackAddReactionTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"channel":{"type":"string","description":"Conversation id"},"ts":{"type":"string","description":"ts of the message"},"name":{"type":"string","description":"Emoji name without colons"}},"required":["channel","ts","name"]}`)
}

func (t *SlackAddReactionTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	var args struct {
		Channel string `json:"channel"`
		TS      string `json:"ts"`
		Name    string `json:"name"`
	}
	if err := decodeSlackParams(params, &args); err != nil {
		return nil, err
	}
	name := strings.Trim(strings.TrimSpace(args.Name), ":")
	if strings.TrimSpace(args.Channel) == "" || strings.TrimSpace(args.TS) == "" || name == "" {
		return slackFailed("channel, ts and name are required")
	}
	if !slackWriteApproved(tctx) {
		return slackFailed(slackNotApproved)
	}
	if err := t.c.AddReaction(ctx, args.Channel, args.TS, name); err != nil {
		return slackCallFailed("reactions.add", err)
	}
	return slackWritten(fmt.Sprintf("Added :%s: to %s in %s.", name, args.TS, args.Channel), slackWriteRecord{
		Action: "add_reaction", Channel: args.Channel, TS: args.TS, Reaction: name,
	})
}

// SlackJoinChannelTool joins a public channel as the EA.
type SlackJoinChannelTool struct{ c SlackWriter }

func (t *SlackJoinChannelTool) Name() string    { return ToolSlackJoinChannel }
func (t *SlackJoinChannelTool) Risk() RiskLevel { return RiskCaution }
func (t *SlackJoinChannelTool) Description() string {
	return "Join one public Slack channel as the EA, so the EA can read and post there. Slack does not let the EA join a private channel: a member must invite it."
}
func (t *SlackJoinChannelTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"channel":{"type":"string","description":"Public channel id from slack_list_channels"}},"required":["channel"]}`)
}

func (t *SlackJoinChannelTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var args struct {
		Channel string `json:"channel"`
	}
	if err := decodeSlackParams(params, &args); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.Channel) == "" {
		return slackFailed("channel is required")
	}
	conv, err := t.c.JoinConversation(ctx, args.Channel)
	if err != nil {
		return slackCallFailed("conversations.join", err)
	}
	return slackWritten(fmt.Sprintf("Joined %s.", conv.ID), slackWriteRecord{Action: "join_channel", Channel: conv.ID})
}

// SlackOpenDMTool opens a DM or a group DM as the EA. It sends nothing.
type SlackOpenDMTool struct{ c SlackWriter }

func (t *SlackOpenDMTool) Name() string    { return ToolSlackOpenDM }
func (t *SlackOpenDMTool) Risk() RiskLevel { return RiskCaution }
func (t *SlackOpenDMTool) Description() string {
	return "Open a DM with one Slack user, or a group DM with up to 8 users, and return its conversation id. Opening a DM sends nothing: post with slack_post_message."
}
func (t *SlackOpenDMTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"users":{"type":"array","items":{"type":"string"},"description":"User ids from slack_list_users, 1 to 8"}},"required":["users"]}`)
}

func (t *SlackOpenDMTool) Execute(ctx context.Context, params string, _ *Context) (*Result, error) {
	var args struct {
		Users []string `json:"users"`
	}
	if err := decodeSlackParams(params, &args); err != nil {
		return nil, err
	}
	if len(args.Users) == 0 || len(args.Users) > slackMaxDMUsers {
		return slackFailed(fmt.Sprintf("users must have 1 to %d user ids", slackMaxDMUsers))
	}
	id, err := t.c.OpenDM(ctx, args.Users)
	if err != nil {
		return slackCallFailed("conversations.open", err)
	}
	return slackWritten(fmt.Sprintf(`{"channel":%q}`, id), slackWriteRecord{
		Action: "open_dm", Channel: id, Users: strings.Join(args.Users, ","),
	})
}

// ApprovalQuestion describes one Slack post to the person who must approve it (ApprovalDescriber).
//
// The channel is quoted as the model gave it. A conversation id is not a name, and this tool
// cannot resolve one without a Slack call on the gate's own path, which the gate must not pay.
// The 2026-11-23 case is exactly why the id is still shown: the model looked up a user and built
// a DM id the operator never typed, and the operator could see that only because the id was there.
func (t *SlackPostMessageTool) ApprovalQuestion(args, _ string) string {
	var a struct {
		Channel  string `json:"channel"`
		Text     string `json:"text"`
		ThreadTS string `json:"thread_ts"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(args)), &a); err != nil {
		return ""
	}
	text := strings.TrimSpace(a.Text)
	channel := strings.TrimSpace(a.Channel)
	if text == "" || channel == "" {
		return ""
	}
	where := "in Slack conversation " + channel
	if strings.TrimSpace(a.ThreadTS) != "" {
		where += ", in a thread"
	}
	return fmt.Sprintf("May I post this message %s?\n\n%s", where, quoteForApproval(text))
}
