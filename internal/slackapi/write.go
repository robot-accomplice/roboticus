package slackapi

import (
	"context"
	"net/url"
	"strings"
)

// Escape escapes the three characters Slack's mrkdwn parser treats as control characters. Slack
// reads <...> as a control sequence: <!channel> and <!here> notify a whole conversation, <@U123>
// notifies a user, and <url|label> shows a label that hides the real URL. Text the engine sends
// can echo untrusted Slack text, so none of these may survive as live syntax.
//
// The escape is idempotent: an & that already starts &amp;, &lt; or &gt; stays as it is. A text
// that was escaped once (a queued retry) must not show &amp;lt; to the reader.
func Escape(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '&':
			rest := s[i:]
			if strings.HasPrefix(rest, "&amp;") || strings.HasPrefix(rest, "&lt;") || strings.HasPrefix(rest, "&gt;") {
				b.WriteByte('&')
			} else {
				b.WriteString("&amp;")
			}
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// Posted identifies a message that chat.postMessage wrote.
type Posted struct {
	Channel string `json:"channel"`
	TS      string `json:"ts"`
}

// PostMessage calls chat.postMessage. The caller escapes text (Escape). threadTS, when set,
// posts the text as a reply in that thread. mrkdwn stays on, so only formatting the engine wrote
// is live. unfurl_* is off: a post must not make Slack fetch URLs from the text.
func (c *Client) PostMessage(ctx context.Context, channel, text, threadTS string) (Posted, error) {
	v := url.Values{}
	v.Set("channel", channel)
	v.Set("text", text)
	v.Set("mrkdwn", "true")
	v.Set("unfurl_links", "false")
	v.Set("unfurl_media", "false")
	if threadTS != "" {
		v.Set("thread_ts", threadTS)
	}
	var out Posted
	err := c.Call(ctx, "chat.postMessage", v, &out)
	return out, err
}

// AddReaction calls reactions.add. name is the emoji name without colons.
func (c *Client) AddReaction(ctx context.Context, channel, ts, name string) error {
	v := url.Values{}
	v.Set("channel", channel)
	v.Set("timestamp", ts)
	v.Set("name", name)
	return c.Call(ctx, "reactions.add", v, nil)
}

// JoinConversation calls conversations.join. Slack lets a token join only public channels.
func (c *Client) JoinConversation(ctx context.Context, channel string) (Conversation, error) {
	v := url.Values{}
	v.Set("channel", channel)
	var out struct {
		Channel Conversation `json:"channel"`
	}
	err := c.Call(ctx, "conversations.join", v, &out)
	return out.Channel, err
}

// OpenDM calls conversations.open for one user, or a group DM for up to eight users. It returns
// the conversation id. Opening a DM sends nothing.
func (c *Client) OpenDM(ctx context.Context, users []string) (string, error) {
	v := url.Values{}
	v.Set("users", strings.Join(users, ","))
	v.Set("return_im", "true")
	var out struct {
		Channel Conversation `json:"channel"`
	}
	err := c.Call(ctx, "conversations.open", v, &out)
	return out.Channel.ID, err
}

// PostMessageBlocks calls chat.postMessage with Block Kit blocks. text is the fallback that
// notifications and clients without blocks show. blocks is the JSON array, built by the caller.
func (c *Client) PostMessageBlocks(ctx context.Context, channel, text, threadTS, blocks string) (Posted, error) {
	v := url.Values{}
	v.Set("channel", channel)
	v.Set("text", text)
	v.Set("blocks", blocks)
	v.Set("unfurl_links", "false")
	v.Set("unfurl_media", "false")
	if threadTS != "" {
		v.Set("thread_ts", threadTS)
	}
	var out Posted
	err := c.Call(ctx, "chat.postMessage", v, &out)
	return out, err
}

// UpdateMessage calls chat.update. blocks replaces the message's blocks (a JSON array).
func (c *Client) UpdateMessage(ctx context.Context, channel, ts, text, blocks string) error {
	v := url.Values{}
	v.Set("channel", channel)
	v.Set("ts", ts)
	v.Set("text", text)
	v.Set("blocks", blocks)
	return c.Call(ctx, "chat.update", v, nil)
}

// PostEphemeral calls chat.postEphemeral: user alone sees text, in channel.
func (c *Client) PostEphemeral(ctx context.Context, channel, user, text string) error {
	v := url.Values{}
	v.Set("channel", channel)
	v.Set("user", user)
	v.Set("text", text)
	return c.Call(ctx, "chat.postEphemeral", v, nil)
}
