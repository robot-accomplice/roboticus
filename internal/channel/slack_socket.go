// Slack Socket Mode client. Socket Mode is an outbound WebSocket that the adapter opens to
// Slack, so Roboticus needs no public HTTP endpoint and binds no port for Slack.
// Handles: apps.connections.open, hello, events_api with ACK, disconnect, reconnect with backoff.

package channel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"roboticus/internal/slackapi"
)

const (
	slackInitialBackoff = time.Second
	slackMaxBackoff     = 60 * time.Second
	slackReadLimit      = 1 << 20
)

// errSlackNoHello is returned when a socket session ends before Slack sent hello, so the
// outer loop backs off instead of reconnecting at once.
var errSlackNoHello = errors.New("slack: socket closed before hello")

// slackEnvelope is one Socket Mode frame.
type slackEnvelope struct {
	Type          string          `json:"type"`
	EnvelopeID    string          `json:"envelope_id"`
	Payload       json.RawMessage `json:"payload"`
	RetryAttempt  int             `json:"retry_attempt"`
	RetryReason   string          `json:"retry_reason"`
	Reason        string          `json:"reason"` // disconnect only
	NumConnection int             `json:"num_connections"`
}

// slackFatalAuthCodes are the auth.test error codes that a retry cannot fix: the token is
// wrong, revoked or belongs to a disabled account. The operator must change the keystore.
var slackFatalAuthCodes = map[string]bool{
	"invalid_auth":     true,
	"not_authed":       true,
	"account_inactive": true,
	"token_revoked":    true,
	"token_expired":    true,
}

// RunSocket runs the Socket Mode loop. It blocks until ctx is cancelled, or until Slack
// rejects a token: then it returns the error and the adapter receives nothing more.
func (s *SlackAdapter) RunSocket(ctx context.Context) error {
	if s.cfg.AppToken == "" || s.cfg.Token == "" {
		return fmt.Errorf("slack: socket mode requires the %s token and the app token", s.tokenKeystoreName())
	}
	backoff := slackInitialBackoff
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := s.resolveSelf(ctx)
		if err == nil {
			err = s.socketSession(ctx)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if fatal := slackFatalAuth(err); fatal != nil {
			return fatal
		}
		if err == nil {
			// Slack asked for the reconnect (disconnect frame) after a good session.
			backoff = slackInitialBackoff
			log.Info().Msg("slack: socket reconnecting on server request")
			continue
		}
		log.Warn().Err(err).Dur("backoff", backoff).Msg("slack: socket session failed, retrying")
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return ctx.Err()
		}
		backoff = min(backoff*2, slackMaxBackoff)
	}
}

// slackFatalAuth returns a wrapped error when err is a Slack token rejection, else nil.
func slackFatalAuth(err error) error {
	var apiErr *slackapi.APIError
	if errors.As(err, &apiErr) && slackFatalAuthCodes[apiErr.Code] {
		return fmt.Errorf("slack: token rejected, adapter stopped; check the keystore entry: %w", err)
	}
	return nil
}

// resolveSelf calls auth.test until it knows the user id the Web API token acts as. The socket
// does not open without it. In user mode the EA's own posts carry no bot_id, so the id is the
// only way to drop them; without it the EA would answer its own replies in a loop.
func (s *SlackAdapter) resolveSelf(ctx context.Context) error {
	s.mu.Lock()
	known := s.selfUserID != ""
	s.mu.Unlock()
	if known {
		return nil
	}
	id, err := s.api.AuthTest(ctx)
	if err != nil {
		log.Error().Err(err).Str("mode", s.cfg.Mode).Str("keystore_name", s.tokenKeystoreName()).
			Msg("slack: auth.test failed; the socket does not open without the token's identity")
		return err
	}
	if id.UserID == "" {
		return fmt.Errorf("slack: auth.test returned no user_id")
	}
	s.mu.Lock()
	s.selfUserID = id.UserID
	s.mu.Unlock()
	log.Info().Str("mode", s.cfg.Mode).Str("self_user_id", id.UserID).Str("team_id", id.TeamID).
		Str("bot_id", id.BotID).Msg("slack: identity resolved")
	return nil
}

// socketSession runs one WebSocket connection. It returns nil when Slack asked for a
// reconnect after hello, and an error for every other end.
func (s *SlackAdapter) socketSession(ctx context.Context) error {
	var opened struct {
		URL string `json:"url"`
	}
	if err := s.app.Call(ctx, "apps.connections.open", nil, &opened); err != nil {
		return err
	}
	conn, _, err := websocket.Dial(ctx, opened.URL, nil)
	if err != nil {
		return fmt.Errorf("slack: dial socket: %w", err)
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(slackReadLimit)

	helloSeen := false
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			if !helloSeen {
				return errors.Join(errSlackNoHello, err)
			}
			return fmt.Errorf("slack: socket read: %w", err)
		}
		var env slackEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			log.Warn().Err(err).Int("bytes", len(data)).Msg("slack: undecodable socket frame")
			continue
		}
		// ACK first. Slack retries an envelope it does not see acknowledged within 3 seconds,
		// and the agent turn this message starts can take much longer than that.
		if env.EnvelopeID != "" {
			ack, _ := json.Marshal(map[string]string{"envelope_id": env.EnvelopeID})
			if err := conn.Write(ctx, websocket.MessageText, ack); err != nil {
				return fmt.Errorf("slack: write ack: %w", err)
			}
		}
		switch env.Type {
		case "hello":
			helloSeen = true
			log.Info().Int("num_connections", env.NumConnection).Msg("slack: socket connected")
		case "disconnect":
			log.Info().Str("reason", env.Reason).Msg("slack: server requested disconnect")
			_ = conn.Close(websocket.StatusNormalClosure, "")
			if !helloSeen {
				return errSlackNoHello
			}
			return nil
		case "events_api":
			reason, ev := s.handleEventsAPI(env.Payload)
			logSlackEvent(env, reason, ev)
		case "interactive":
			// Only the approval buttons (KOP-310). Any other interaction is dropped.
			reason := s.handleInteractive(env.Payload)
			log.Info().Str("envelope_id", env.EnvelopeID).Str("outcome", string(reason)).
				Msg("slack: interactive envelope")
		default:
			// slash_commands envelopes are acknowledged and ignored: the adapter does not
			// offer them.
			log.Debug().Str("type", env.Type).Str("envelope_id", env.EnvelopeID).Msg("slack: envelope ignored")
		}
	}
}

// logSlackEvent writes one structured line per events_api envelope: which envelope, which
// event, where it came from, and what the adapter did with it. It never logs message text.
func logSlackEvent(env slackEnvelope, reason slackDropReason, ev slackMessageEvent) {
	var e *zerolog.Event
	switch reason {
	case slackAccepted, slackDropNotAllowed, slackDropDuplicate:
		e = log.Info()
	case slackDropDecode:
		e = log.Warn()
	default:
		e = log.Debug()
	}
	outcome := string(reason)
	if reason == slackAccepted {
		outcome = "accepted"
	}
	e.Str("envelope_id", env.EnvelopeID).
		Int("retry_attempt", env.RetryAttempt).
		Str("event_id", ev.EventID).
		Str("event_type", ev.Event.Type).
		Str("subtype", ev.Event.Subtype).
		Str("channel", ev.Event.Channel).
		Str("channel_type", ev.Event.ChannelType).
		Str("user", ev.Event.User).
		Str("outcome", outcome).
		Msg("slack: event")
}
