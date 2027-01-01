// Package slackapi is the Slack Web API client that the Slack channel adapter and the Slack
// agent tools share. It holds no domain logic: it sends one Web API call with one token and
// decodes the reply. The token comes from the keystore; this package never reads config or the
// environment.
package slackapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"roboticus/internal/httpx"
)

const (
	// DefaultBase is the Slack Web API base URL.
	DefaultBase = "https://slack.com/api"
	// maxResponseBytes bounds one Web API reply.
	maxResponseBytes = 4 << 20
	defaultTimeout   = 30 * time.Second
)

// Client calls Slack Web API methods with one token. A user token (xoxp-) acts as the EA's own
// Slack user; a bot token (xoxb-) acts as the Slack app's bot user.
type Client struct {
	token string
	base  string
	http  httpx.HTTPDoer
}

// New returns a Client. An empty base uses DefaultBase; a nil doer uses a default http.Client.
func New(token, base string, doer httpx.HTTPDoer) *Client {
	if base == "" {
		base = DefaultBase
	}
	if doer == nil {
		doer = &http.Client{Timeout: defaultTimeout}
	}
	return &Client{token: token, base: strings.TrimRight(base, "/"), http: doer}
}

// APIError is an HTTP failure or an ok:false reply from the Web API. Code is Slack's error
// string, for example "not_in_channel" or "missing_scope".
type APIError struct {
	Method string
	Status int
	Code   string
	// Needed is the scope Slack names in a missing_scope reply.
	Needed string
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("slack %s: status %d, error %q", e.Method, e.Status, e.Code)
	if e.Needed != "" {
		msg += fmt.Sprintf(" (needed scope %q)", e.Needed)
	}
	return msg
}

// Call POSTs args form-encoded to a Web API method and decodes the reply into out (out may be
// nil). Form encoding is used for every method because Slack accepts it on all of them, while
// some read methods do not accept a JSON body. Slack reports most failures as HTTP 200 with
// ok:false, so both the status and the ok field are checked.
func (c *Client) Call(ctx context.Context, method string, args url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+method, strings.NewReader(args.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("slack %s: %w", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("slack %s: read body: %w", method, err)
	}
	var envelope struct {
		OK     bool   `json:"ok"`
		Error  string `json:"error"`
		Needed string `json:"needed"`
	}
	_ = json.Unmarshal(raw, &envelope)
	if resp.StatusCode != http.StatusOK || !envelope.OK {
		return &APIError{Method: method, Status: resp.StatusCode, Code: envelope.Error, Needed: envelope.Needed}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("slack %s: decode reply: %w", method, err)
	}
	return nil
}

// Identity is the auth.test reply: who the token acts as.
type Identity struct {
	UserID string `json:"user_id"`
	TeamID string `json:"team_id"`
	User   string `json:"user"`
	BotID  string `json:"bot_id"`
}

// AuthTest returns the identity of the token.
func (c *Client) AuthTest(ctx context.Context) (Identity, error) {
	var id Identity
	err := c.Call(ctx, "auth.test", nil, &id)
	return id, err
}
