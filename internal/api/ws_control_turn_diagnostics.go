// Code organization: part of package api, split from ws_control_cron_sessions.go by
// responsibility (the turn RCA / canonical-diagnostics fetch) to honor the ~500-line cap.
package api

import (
	"context"
	"time"

	"roboticus/internal/api/routes"
)

// handleTurnDiagnosticsControl returns the canonical turn-diagnostics artifact (summary +
// event trail) for a turn, so the dashboard RCA renders the canonical view instead of the
// trace-only fallback. The traces snapshot carries only a has_diagnostics flag (the full
// row is too heavy to push for every turn on every traces update), so the dashboard
// fetches this lazily when a turn is expanded.
func handleTurnDiagnosticsControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	turnID := stringFromPatch(cmd.Patch, "turn_id")
	if deps.Store == nil {
		return controlErrorWithRequest("turn.diagnostics.error", wsErrStoreUnavailable, wsMsgStateStoreUnavailable, nil, requestID)
	}
	data, err := routes.TurnDiagnosticsData(ctx, deps.Store, turnID)
	if err != nil {
		return controlErrorWithRequest("turn.diagnostics.error", "not_found", "turn diagnostics not found", nil, requestID)
	}
	data[wsFieldRequestID] = requestID
	return ServerMessage{
		Type:      "turn.diagnostics.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
