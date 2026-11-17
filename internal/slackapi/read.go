package slackapi

import (
	"context"
	"net/url"
	"strconv"
)

// MaxPageLimit is the largest page size the read methods ask Slack for.
const MaxPageLimit = 200

// Conversation is one entry of conversations.list.
type Conversation struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	IsChannel  bool   `json:"is_channel"`
	IsPrivate  bool   `json:"is_private"`
	IsIM       bool   `json:"is_im"`
	IsMPIM     bool   `json:"is_mpim"`
	IsMember   bool   `json:"is_member"`
	IsArchived bool   `json:"is_archived"`
	// User is the other member of a direct message (is_im).
	User string `json:"user"`
}

// User is one entry of users.list.
type User struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	RealName string `json:"real_name"`
	IsBot    bool   `json:"is_bot"`
	Deleted  bool   `json:"deleted"`
}

// Message is one message from conversations.history, conversations.replies or search.messages.
type Message struct {
	TS         string `json:"ts"`
	User       string `json:"user"`
	BotID      string `json:"bot_id"`
	Text       string `json:"text"`
	ThreadTS   string `json:"thread_ts"`
	ReplyCount int    `json:"reply_count"`
	// Channel is set only on search.messages results.
	Channel struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"channel"`
}

// Page is one page of a list reply. NextCursor is empty on the last page.
type Page[T any] struct {
	Items      []T
	NextCursor string
}

type responseMetadata struct {
	NextCursor string `json:"next_cursor"`
}

func pageArgs(limit int, cursor string) url.Values {
	v := url.Values{}
	if limit <= 0 || limit > MaxPageLimit {
		limit = MaxPageLimit
	}
	v.Set("limit", strconv.Itoa(limit))
	if cursor != "" {
		v.Set("cursor", cursor)
	}
	return v
}

// ListConversations calls conversations.list. types is Slack's comma list, for example
// "public_channel,private_channel,im,mpim".
func (c *Client) ListConversations(ctx context.Context, types string, limit int, cursor string) (Page[Conversation], error) {
	v := pageArgs(limit, cursor)
	v.Set("exclude_archived", "true")
	if types != "" {
		v.Set("types", types)
	}
	var out struct {
		Channels []Conversation   `json:"channels"`
		Meta     responseMetadata `json:"response_metadata"`
	}
	err := c.Call(ctx, "conversations.list", v, &out)
	return Page[Conversation]{Items: out.Channels, NextCursor: out.Meta.NextCursor}, err
}

// ListUsers calls users.list.
func (c *Client) ListUsers(ctx context.Context, limit int, cursor string) (Page[User], error) {
	var out struct {
		Members []User           `json:"members"`
		Meta    responseMetadata `json:"response_metadata"`
	}
	err := c.Call(ctx, "users.list", pageArgs(limit, cursor), &out)
	return Page[User]{Items: out.Members, NextCursor: out.Meta.NextCursor}, err
}

// History calls conversations.history: the newest messages of a conversation, newest first.
func (c *Client) History(ctx context.Context, channel string, limit int, cursor string) (Page[Message], error) {
	v := pageArgs(limit, cursor)
	v.Set("channel", channel)
	var out struct {
		Messages []Message        `json:"messages"`
		Meta     responseMetadata `json:"response_metadata"`
	}
	err := c.Call(ctx, "conversations.history", v, &out)
	return Page[Message]{Items: out.Messages, NextCursor: out.Meta.NextCursor}, err
}

// Replies calls conversations.replies: the parent message of a thread and its replies.
func (c *Client) Replies(ctx context.Context, channel, threadTS string, limit int, cursor string) (Page[Message], error) {
	v := pageArgs(limit, cursor)
	v.Set("channel", channel)
	v.Set("ts", threadTS)
	var out struct {
		Messages []Message        `json:"messages"`
		Meta     responseMetadata `json:"response_metadata"`
	}
	err := c.Call(ctx, "conversations.replies", v, &out)
	return Page[Message]{Items: out.Messages, NextCursor: out.Meta.NextCursor}, err
}

// SearchMessages calls search.messages. It needs a user token: Slack refuses bot tokens.
func (c *Client) SearchMessages(ctx context.Context, query string, count int) ([]Message, error) {
	if count <= 0 || count > 100 {
		count = 100
	}
	v := url.Values{}
	v.Set("query", query)
	v.Set("count", strconv.Itoa(count))
	v.Set("sort", "timestamp")
	var out struct {
		Messages struct {
			Matches []Message `json:"matches"`
		} `json:"messages"`
	}
	err := c.Call(ctx, "search.messages", v, &out)
	return out.Messages.Matches, err
}
