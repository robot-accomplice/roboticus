// Slack Socket Mode client. Socket Mode is an outbound WebSocket that the adapter opens to
// Slack, so Kopos needs no public HTTP endpoint and binds no port for Slack.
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

// RunSocket runs the Socket Mode loop. It blocks until ctx is cancelled.
func (s *SlackAdapter) RunSocket(ctx context.Context) error {
	if s.cfg.AppToken == "" || s.cfg.BotToken == "" {
		return fmt.Errorf("slack: socket mode requires both the bot token and the app token")
	}
	backoff := slackInitialBackoff
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.learnBotUserID(ctx)
		err := s.socketSession(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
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

// learnBotUserID calls auth.test once to learn the bot's user id. The id makes mentions and
// self-messages exact. Without it the adapter still works: bot_id drops the bot's own posts,
// and the daemon's mention filter falls back to the agent name.
func (s *SlackAdapter) learnBotUserID(ctx context.Context) {
	s.mu.Lock()
	known := s.botUserID != ""
	s.mu.Unlock()
	if known {
		return
	}
	var out struct {
		UserID string `json:"user_id"`
		TeamID string `json:"team_id"`
	}
	if err := s.callAPI(ctx, "auth.test", s.cfg.BotToken, struct{}{}, &out); err != nil {
		log.Error().Err(err).Msg("slack: auth.test failed; check the slack_bot_token keystore entry")
		return
	}
	s.mu.Lock()
	s.botUserID = out.UserID
	s.mu.Unlock()
	log.Info().Str("bot_user_id", out.UserID).Str("team_id", out.TeamID).Msg("slack: bot identity resolved")
}

// socketSession runs one WebSocket connection. It returns nil when Slack asked for a
// reconnect after hello, and an error for every other end.
func (s *SlackAdapter) socketSession(ctx context.Context) error {
	var opened struct {
		URL string `json:"url"`
	}
	if err := s.callAPI(ctx, "apps.connections.open", s.cfg.AppToken, struct{}{}, &opened); err != nil {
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
		default:
			// slash_commands and interactive envelopes are acknowledged and ignored: the
			// adapter does not offer them.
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
