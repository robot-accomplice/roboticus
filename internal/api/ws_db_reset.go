package api

import (
	"context"
	"time"
)

// handleDBResetControl truncates all runtime data through the daemon's OWN Store
// connection (schema preserved). Routing `roboticus reset` through the daemon — when
// one is running — avoids opening the live database from a second CLI process, the
// cross-process writer contention/corruption vector this whole change closes; it is
// the same pattern as daemon-routed `mechanic --repair`.
//
// Reset is destructive, so it requires ConfirmUnsafe on the control command. The CLI
// performs the interactive "type YES" confirmation before sending, and sets
// ConfirmUnsafe so the daemon will not wipe data on an unconfirmed command.
func handleDBResetControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	if deps.Store == nil {
		return controlErrorWithRequest("db.reset.error", "store_unavailable", "database is unavailable", nil, requestID)
	}
	if !cmd.ConfirmUnsafe {
		return controlErrorWithRequest("db.reset.error", "confirmation_required",
			"reset is destructive; confirm_unsafe is required", nil, requestID)
	}
	if err := deps.Store.TruncateAllData(); err != nil {
		return controlErrorWithRequest("db.reset.error", "reset_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "db.reset.completed",
		Data:      map[string]any{"request_id": requestID, "status": "ok"},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
