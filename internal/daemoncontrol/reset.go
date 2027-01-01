package daemoncontrol

import (
	"context"
	"fmt"
	"time"

	"github.com/coder/websocket"

	"roboticus/internal/api"
)

const dbResetCommand = "db.reset.run"

// RunReset asks the running daemon to truncate all runtime data through its own DB
// connection (schema preserved). Routing through the daemon avoids opening the live
// database from a second process (a writer contention/corruption vector); it mirrors
// RunMaintenance. Reset is destructive, so ConfirmUnsafe is set — the CLI performs the
// interactive confirmation before calling this. Returns the daemon's response map.
func (c Client) RunReset(ctx context.Context) (map[string]any, error) {
	conn, cancel, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()

	requestID := fmt.Sprintf("cli-db-reset-%d", time.Now().UnixNano())
	if err := writeJSON(ctx, conn, api.ClientMessage{
		Type: api.MsgControl,
		Data: mustMarshal(api.ControlCommand{
			Command:       dbResetCommand,
			ConfirmUnsafe: true,
			Patch:         map[string]any{"request_id": requestID},
		}),
	}); err != nil {
		return nil, fmt.Errorf("send db reset: %w", err)
	}
	for {
		var msg api.ServerMessage
		if err := readJSON(ctx, conn, &msg); err != nil {
			return nil, fmt.Errorf("read db reset response: %w", err)
		}
		if msg.Type != "db.reset.completed" && msg.Type != "db.reset.error" {
			continue
		}
		data, ok := msg.Data.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("db reset response had unexpected shape")
		}
		if msg.Type == "db.reset.error" {
			return data, fmt.Errorf("%v", data["detail"])
		}
		return data, nil
	}
}
