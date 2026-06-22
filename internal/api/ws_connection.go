package api

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// wsConn bundles the per-connection state shared between the read and write
// pumps of a WebSocket session.
type wsConn struct {
	conn      *websocket.Conn
	ctx       context.Context
	deps      WSHandlerDeps
	topics    *TopicRegistry
	writeLock sync.Mutex
	// controlInFlight is set while the read pump is synchronously processing a
	// control command. Long-running control commands (notably db.maintenance.run,
	// which performs RunMaintenance + RunHygiene) block the read pump, so no
	// inbound message arrives to reset the idle timer. Without this guard the
	// write pump would fire the idle timeout and close the connection mid-op,
	// surfacing to the client as "received close frame: ... idle timeout". The
	// write pump consults this flag and re-arms the idle timer instead of closing
	// while a command is actively running — the connection is demonstrably alive
	// and doing requested work, not idle.
	controlInFlight atomic.Bool
}

// writeJSON serializes writes to the WebSocket connection.
func (c *wsConn) writeJSON(data []byte) error {
	c.writeLock.Lock()
	defer c.writeLock.Unlock()
	return c.conn.Write(c.ctx, websocket.MessageText, data)
}

// pushSnapshot sends the current state for a topic.
func (c *wsConn) pushSnapshot(topic string) {
	if c.deps.Snapshots == nil {
		return
	}
	fn, ok := c.deps.Snapshots[topic]
	if !ok {
		return
	}
	snap := fn()
	if snap == nil {
		return
	}
	payload, err := json.Marshal(ServerMessage{
		Type:      topic + ".snapshot",
		Data:      snap,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return
	}
	_ = c.writeJSON(payload)
}

// runReadPump parses client messages and routes them until the connection
// closes. It resets idleTimer on every inbound message and closes clientDone
// on exit.
func (c *wsConn) runReadPump(idleTimeout time.Duration, idleTimer *time.Timer, clientDone chan struct{}) {
	defer close(clientDone)
	for {
		_, msg, err := c.conn.Read(c.ctx)
		if err != nil {
			return
		}
		// Reset idle timer on any client message.
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C:
			default:
			}
		}
		idleTimer.Reset(idleTimeout)

		// Parse client message.
		var cm ClientMessage
		if err := json.Unmarshal(msg, &cm); err != nil {
			continue // ignore malformed messages
		}

		switch cm.Type {
		case MsgSubscribe:
			c.topics.Subscribe(cm.Topics)
			// Push initial snapshot for each newly subscribed topic.
			for _, t := range cm.Topics {
				c.pushSnapshot(t)
			}
			ack, _ := json.Marshal(map[string]any{
				"type": "subscribed", "topics": cm.Topics,
			})
			_ = c.writeJSON(ack)

		case MsgUnsubscribe:
			c.topics.Unsubscribe(cm.Topics)
			ack, _ := json.Marshal(map[string]any{
				"type": "unsubscribed", "topics": cm.Topics,
			})
			_ = c.writeJSON(ack)

		case MsgControl:
			// Mark in-flight so a long-running control command (e.g.
			// db.maintenance.run) does not get killed by the idle timeout while
			// the read pump is blocked here. The write pump (sole owner of the
			// idle-timer firing decision) re-arms the timer instead of closing
			// while this is set, and the read pump's per-message reset below
			// restarts the idle window once the command completes.
			c.controlInFlight.Store(true)
			reply := handleWebSocketControl(c.ctx, c.deps, cm.Data)
			c.controlInFlight.Store(false)
			payload, _ := json.Marshal(reply)
			_ = c.writeJSON(payload)

		default:
			// Unknown message type — ack and ignore.
			ack, _ := json.Marshal(map[string]string{"type": "ack"})
			_ = c.writeJSON(ack)
		}
	}
}

// runWritePump forwards EventBus events and keepalive pings to the client until
// the context is canceled, the client disconnects, or the idle timer fires.
func (c *wsConn) runWritePump(sub chan string, pingTicker, jsonPingTicker *time.Ticker, idleTimeout time.Duration, idleTimer *time.Timer, clientDone chan struct{}) {
	for {
		select {
		case <-c.ctx.Done():
			_ = c.conn.Close(websocket.StatusNormalClosure, "server shutting down")
			return
		case <-clientDone:
			return
		case <-idleTimer.C:
			// Do not close while a control command is actively running: the
			// connection is alive and doing requested work, not idle. A long
			// op (db.maintenance.run) blocks the read pump, so no inbound
			// message resets the timer; re-arm here and re-check on the next
			// fire. The channel was just drained by this receive, so Reset is
			// safe (the timer is fired/stopped).
			if c.controlInFlight.Load() {
				idleTimer.Reset(idleTimeout)
				continue
			}
			_ = c.conn.Close(websocket.StatusNormalClosure, "idle timeout")
			return
		case <-pingTicker.C:
			_ = c.conn.Ping(c.ctx)
		case <-jsonPingTicker.C:
			jsonPing, _ := json.Marshal(map[string]string{
				"type":      "ping",
				"timestamp": time.Now().UTC().Format(time.RFC3339),
			})
			_ = c.writeJSON(jsonPing)
		case event := <-sub:
			// Filter: only deliver events matching subscribed topics.
			// Pipeline lifecycle events (agent_working, stream_start, etc.) are always delivered.
			if shouldDeliverEvent(event, c.topics) {
				if err := c.writeJSON([]byte(event)); err != nil {
					return
				}
			}
		}
	}
}
