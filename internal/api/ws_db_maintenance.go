package api

import (
	"context"
	"time"

	"roboticus/internal/db"
)

// handleDBMaintenanceControl runs the consolidated database-maintenance pipeline
// through the daemon's own Store connection. Routing through the daemon (rather
// than opening the live DB from a second CLI process) avoids a cross-process
// corruption vector, so this is the path mechanic --repair uses while the daemon
// is up. It is online-safe: incremental vacuum only, never a full VACUUM.
func handleDBMaintenanceControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	if deps.Store == nil {
		return controlErrorWithRequest("db.maintenance.error", "store_unavailable", "database is unavailable", nil, requestID)
	}
	prune, _ := cmd.Patch["prune"].(bool)

	report, err := deps.Store.RunMaintenance(ctx, db.MaintenanceOptions{Prune: prune, Vacuum: true})
	if err != nil {
		return controlErrorWithRequest("db.maintenance.error", "maintenance_failed", err.Error(), nil, requestID)
	}
	return ServerMessage{
		Type:      "db.maintenance.completed",
		Data:      map[string]any{"request_id": requestID, "report": report},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
