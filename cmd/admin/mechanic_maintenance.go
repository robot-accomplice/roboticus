package admin

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/viper"

	"roboticus/internal/core"
	"roboticus/internal/daemoncontrol"
	"roboticus/internal/db"
)

// mechanicDaemonEndpoint resolves the running daemon's gateway URL the same way
// the circuit control command does: an explicit gateway.url override, else the
// configured server bind/port.
func mechanicDaemonEndpoint(cfg core.Config) string {
	if endpoint := strings.TrimSpace(viper.GetString("gateway.url")); endpoint != "" {
		return endpoint
	}
	bind := strings.TrimSpace(cfg.Server.Bind)
	if bind == "" || bind == "0.0.0.0" || bind == "::" {
		bind = "127.0.0.1"
	}
	port := cfg.Server.Port
	if port == 0 {
		port = core.DefaultServerPort
	}
	return fmt.Sprintf("http://%s:%d", bind, port)
}

// daemonReachable probes the daemon health endpoint with a short timeout.
func daemonReachable(endpoint string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/api/health", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return resp.StatusCode == http.StatusOK
}

// runConsolidatedMaintenance runs the folded-in defrag database maintenance
// (snapshot-safe integrity check, FTS rebuild, stale-data prune, vacuum). When
// the daemon is running it routes through the daemon's own connection — avoiding
// a second-process write path that is itself a corruption vector — and uses the
// online-safe incremental vacuum. When no daemon is up it runs locally with a
// full VACUUM.
func runConsolidatedMaintenance(ctx context.Context, store *db.Store, cfg core.Config, report map[string]any, jsonOut bool) {
	endpoint := mechanicDaemonEndpoint(cfg)
	if endpoint != "" && daemonReachable(endpoint) {
		if !jsonOut {
			fmt.Println("  📡 Routing maintenance through the running daemon (avoids second-process writes)...")
		}
		client := daemoncontrol.Client{Endpoint: endpoint, Timeout: 60 * time.Second}
		data, err := client.RunMaintenance(ctx, true)
		if err != nil {
			report["maintenance"] = map[string]any{"status": "failed", "routed_via": "daemon", "detail": err.Error()}
			if !jsonOut {
				printMechanicAction(mechanicRepairAction{Name: "maintenance", Status: "failed", Detail: err.Error()})
			}
			return
		}
		report["maintenance"] = map[string]any{"status": "repaired", "routed_via": "daemon", "report": data["report"]}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "maintenance", Status: "repaired", Detail: "ran via daemon (fts rebuild, prune, incremental vacuum)"})
		}
		return
	}

	rep, err := store.RunMaintenance(ctx, db.MaintenanceOptions{Prune: true, FullVacuum: true})
	if err != nil {
		report["maintenance"] = map[string]any{"status": "failed", "routed_via": "local", "detail": err.Error()}
		if !jsonOut {
			printMechanicAction(mechanicRepairAction{Name: "maintenance", Status: "failed", Detail: err.Error()})
		}
		return
	}
	report["maintenance"] = map[string]any{"status": "repaired", "routed_via": "local", "report": rep}
	if !jsonOut {
		printMechanicAction(mechanicRepairAction{
			Name:   "maintenance",
			Status: "repaired",
			Detail: fmt.Sprintf("fts_rebuilt=%v leases_cleared=%d abuse_pruned=%d vacuumed=%v %.2f MB",
				rep.FTSRebuilt, rep.LeasesCleared, rep.AbuseEventsPruned, rep.Vacuumed, rep.SizeMB),
		})
	}
}
