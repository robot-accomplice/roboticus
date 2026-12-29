package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/rs/zerolog/log"
)

// ErrSentUnconfirmed marks a CDP command that was written to Chrome but whose response was not
// observed before the context was cancelled or the wait timed out. The command MAY have taken
// effect. For an actuation command (a click's mouse dispatch, a submit) the caller must surface
// this as "may have landed -- re-read before retrying" rather than a plain failure, so a weak
// model does not re-submit and double-fire the side effect.
var ErrSentUnconfirmed = errors.New("command sent but result unconfirmed")

// CdpTarget represents a CDP debugging target.
type CdpTarget struct {
	ID                   string `json:"id"`
	URL                  string `json:"url"`
	Title                string `json:"title"`
	Type                 string `json:"type"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// cdpResult carries either a successful result or a CDP protocol error.
type cdpResult struct {
	Result json.RawMessage
	Err    error
}

// EventHandler receives CDP events (frames carrying a method and no id). It is
// invoked on a dedicated dispatch goroutine, NEVER on the read loop, so a handler
// may safely call SendCommand -- which is required: answering a blocking
// Page.javascriptDialogOpening needs a Page.handleJavaScriptDialog round-trip, and
// issuing that from the read loop would deadlock (the reply can only be delivered
// by the very loop that is blocked waiting for it).
type EventHandler func(method string, params json.RawMessage)

// cdpEventQueueSize bounds the event backlog for the HANDLED events only (see
// handledCdpEvents). Events are NOT advisory -- Page.javascriptDialogOpening is the only thing
// that unblocks a wedged renderer -- which is why the queue is filtered at enqueue rather than
// absorbing every Network.* frame, and why a drop here is logged as an error.
const cdpEventQueueSize = 64

// CdpSession wraps a WebSocket connection to a CDP target.
type CdpSession struct {
	conn      *websocket.Conn
	commandID atomic.Int64
	mu        sync.Mutex
	pending   map[int64]chan cdpResult
	timeout   time.Duration
	cancel    context.CancelFunc
	events    chan cdpEvent
	handlerMu sync.RWMutex
	handler   EventHandler
}

// cdpEvent is a CDP event frame: a method plus params, with no id.
type cdpEvent struct {
	Method string
	Params json.RawMessage
}

// SetEventHandler registers the callback for CDP events. Safe to call at any time;
// a nil handler simply drops events.
func (s *CdpSession) SetEventHandler(h EventHandler) {
	s.handlerMu.Lock()
	s.handler = h
	s.handlerMu.Unlock()
}

func (s *CdpSession) eventHandler() EventHandler {
	s.handlerMu.RLock()
	defer s.handlerMu.RUnlock()
	return s.handler
}

// dispatchEvents delivers queued events to the handler off the read loop.
func (s *CdpSession) dispatchEvents(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-s.events:
			if h := s.eventHandler(); h != nil {
				h(ev.Method, ev.Params)
			}
		}
	}
}

// CdpCommand is a JSON-RPC message sent to CDP.
type cdpCommand struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

// cdpResponse is a frame from CDP: either a JSON-RPC response (id + result/error)
// or an event (method + params, no id). Both shapes arrive on the same socket, so
// one struct decodes both and the read loop routes on which fields are populated.
type cdpResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cdpError       `json:"error,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// ConnectCdp connects to a CDP target's WebSocket URL.
func ConnectCdp(ctx context.Context, wsURL string, timeout time.Duration) (*CdpSession, error) {
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("cdp connect: %w", err)
	}
	conn.SetReadLimit(10 * 1024 * 1024)

	readCtx, cancel := context.WithCancel(ctx)
	s := &CdpSession{
		conn:    conn,
		pending: make(map[int64]chan cdpResult),
		timeout: timeout,
		cancel:  cancel,
		events:  make(chan cdpEvent, cdpEventQueueSize),
	}

	go s.readLoop(readCtx)
	go s.dispatchEvents(readCtx)
	return s, nil
}

// Close shuts down the CDP session.
func (s *CdpSession) Close() {
	s.cancel()
	_ = s.conn.Close(websocket.StatusNormalClosure, "done")
}

// SendCommand sends a CDP method call and waits for the response.
// Returns a protocol-level error if Chrome returns a CDP error frame.
func (s *CdpSession) SendCommand(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := s.commandID.Add(1)
	ch := make(chan cdpResult, 1)

	s.mu.Lock()
	s.pending[id] = ch
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()

	cmd := cdpCommand{ID: id, Method: method, Params: params}
	data, _ := json.Marshal(cmd)

	// The WRITE must NOT inherit the caller's cancellation. coder/websocket tears down the whole
	// CONNECTION when a write context is cancelled, so a turn that times out or is cancelled
	// mid-write killed the session outright: reads then self-healed via the recovery path while
	// clicks (non-idempotent, never retried) stayed permanently dead, with nothing explaining why.
	// Keep values, drop cancellation, and bound it with the session timeout instead.
	writeCtx, cancelWrite := context.WithTimeout(context.WithoutCancel(ctx), s.timeout)
	defer cancelWrite()
	if err := s.conn.Write(writeCtx, websocket.MessageText, data); err != nil {
		return nil, fmt.Errorf("cdp send: %w", err)
	}

	// The command is now DELIVERED to Chrome. A cancellation or timeout from here on means the
	// response was not observed -- NOT that the command did not run. For an actuation command (a
	// mouse dispatch behind a click, a form submit) the side effect may already have landed, so the
	// caller must not treat this as "nothing happened" and blindly retry. Wrap both post-write exits
	// in ErrSentUnconfirmed so the actuation layer can tell the model to re-read before re-acting.
	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Result, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("cdp command %q: %w: %w", method, ErrSentUnconfirmed, ctx.Err())
	case <-time.After(s.timeout):
		return nil, fmt.Errorf("cdp command %q timed out after send: %w", method, ErrSentUnconfirmed)
	}
}

func (s *CdpSession) readLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		_, data, err := s.conn.Read(ctx)
		if err != nil {
			// CDP-1 / no-silent-failures: when the read loop dies, every subsequent SendCommand
			// pays the full timeout before failing with no explanation of WHY the session went
			// deaf. Say so, matching the loud-drop discipline the event queue already uses. A
			// context cancellation is the ordinary shutdown path (Debug); any other error is a
			// real teardown that recovery/diagnostics need to see (Warn).
			if ctx.Err() != nil {
				log.Debug().Msg("cdp: read loop stopped (context cancelled)")
			} else {
				log.Warn().Err(err).Msg("cdp: read loop exited on a connection error; the session is now deaf and every command will time out until it is recovered")
			}
			return
		}

		var resp cdpResponse
		if err := json.Unmarshal(data, &resp); err != nil {
			continue
		}

		if resp.ID > 0 {
			s.mu.Lock()
			ch, ok := s.pending[resp.ID]
			s.mu.Unlock()
			if ok {
				if resp.Error != nil {
					ch <- cdpResult{Err: fmt.Errorf("cdp: %s (%d)", resp.Error.Message, resp.Error.Code)}
				} else {
					ch <- cdpResult{Result: resp.Result}
				}
			}
			continue
		}
		// Event frame (no id). Queue it for the dispatch goroutine; never handle it
		// inline, and never block here -- a stalled handler must not wedge the socket
		// and strand every pending command.
		//
		// FILTERED at enqueue, and that filter is load-bearing. Page/Runtime/Network are all
		// enabled, so a real site emits hundreds of Network.* and Runtime.consoleAPICalled
		// frames per second. Queueing everything meant a burst could evict
		// Page.javascriptDialogOpening out of a bounded buffer -- and that event is the ONLY
		// thing that unblocks a renderer sitting on a modal. Dropping it reproduces the exact
		// hang this plumbing was built to end, with nothing in the log to explain it. Only
		// frames we actually handle are queued, so the buffer can no longer be flooded by
		// traffic nobody reads.
		if resp.Method != "" && handledCdpEvents[resp.Method] {
			select {
			case s.events <- cdpEvent{Method: resp.Method, Params: resp.Params}:
			default:
				// A handled event we could not queue is a correctness problem, never a
				// statistic: say so loudly rather than dropping it in silence.
				log.Error().Str("method", resp.Method).
					Msg("cdp: event queue full, dropped a HANDLED event; a dialog may go unanswered and wedge the page")
			}
		}
	}
}

// FindPageTarget discovers the first "page" type target from the CDP HTTP API.
func FindPageTarget(baseURL string) (*CdpTarget, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(baseURL + "/json/list")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var targets []CdpTarget
	if err := json.Unmarshal(body, &targets); err != nil {
		return nil, err
	}

	for _, t := range targets {
		if t.Type == cdpTargetTypePage && t.WebSocketDebuggerURL != "" {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("no page target found")
}

// handledCdpEvents is the set of CDP events the browser actually acts on. The read loop
// enqueues ONLY these. Adding a handler means adding its method here; forgetting to is a
// silent no-op, so keep the two together.
var handledCdpEvents = map[string]bool{
	"Page.javascriptDialogOpening": true,
	"Page.downloadWillBegin":       true,
}
