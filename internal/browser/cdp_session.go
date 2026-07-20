package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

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

// cdpEventQueueSize bounds the event backlog. Events are advisory (dialogs,
// downloads, target lifecycle); dropping the oldest under a flood is preferable to
// blocking the read loop, which would stall every in-flight command.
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

	if err := s.conn.Write(ctx, websocket.MessageText, data); err != nil {
		return nil, fmt.Errorf("cdp send: %w", err)
	}

	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(s.timeout):
		return nil, fmt.Errorf("cdp command %q timed out", method)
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
		if resp.Method != "" {
			select {
			case s.events <- cdpEvent{Method: resp.Method, Params: resp.Params}:
			default:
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
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("no page target found")
}
