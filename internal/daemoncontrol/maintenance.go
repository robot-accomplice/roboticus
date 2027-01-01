package daemoncontrol

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/coder/websocket"

	"roboticus/internal/api"
)

const dbMaintenanceCommand = "db.maintenance.run"

// Ping reports whether the daemon control seam is reachable. It uses the WS
// control endpoint (not an internal REST seam), so callers on product surfaces
// can probe daemon liveness without violating the API boundary.
func (c Client) Ping(ctx context.Context) error {
	conn, cancel, err := c.dial(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	_ = conn.Close(websocket.StatusNormalClosure, "ping")
	return nil
}

// Running reports whether a daemon answers at the endpoint. A daemon that answers and
// refuses the caller returns (true, ErrRefused): it is running, so the caller must abort
// and must not write the database from a second process. Any other failure is "not running".
func (c Client) Running(ctx context.Context) (bool, error) {
	if strings.TrimSpace(c.Endpoint) == "" {
		return false, nil
	}
	err := c.Ping(ctx)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrRefused):
		return true, err
	default:
		return false, nil
	}
}

// RunMaintenance asks the running daemon to run database maintenance through its
// own connection. Routing through the daemon avoids opening the live DB from a
// second process (a corruption vector); the daemon path is online-safe
// (incremental vacuum, never a full VACUUM). Returns the maintenance report map.
func (c Client) RunMaintenance(ctx context.Context, prune bool) (map[string]any, error) {
	conn, cancel, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	requestID := fmt.Sprintf("cli-db-maintenance-%d", time.Now().UnixNano())
	if err := writeJSON(ctx, conn, api.ClientMessage{
		Type: api.MsgControl,
		Data: mustMarshal(api.ControlCommand{
			Command: dbMaintenanceCommand,
			Patch: map[string]any{
				"prune":      prune,
				"request_id": requestID,
			},
		}),
	}); err != nil {
		return nil, fmt.Errorf("send db maintenance: %w", err)
	}
	for {
		var msg api.ServerMessage
		if err := readJSON(ctx, conn, &msg); err != nil {
			return nil, fmt.Errorf("read db maintenance response: %w", err)
		}
		if msg.Type != "db.maintenance.completed" && msg.Type != "db.maintenance.error" {
			continue
		}
		data, ok := msg.Data.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("db maintenance response had unexpected shape")
		}
		if msg.Type == "db.maintenance.error" {
			return data, fmt.Errorf("%v", data["detail"])
		}
		return data, nil
	}
}
