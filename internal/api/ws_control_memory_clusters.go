// Code organization: the memory knowledge-graph cluster dashboard control, split from
// ws_control_dispatch.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"time"
)

// handleMemoryClustersListControl returns the persisted knowledge-graph clusters (id, keyword
// label, member count) for the dashboard Memory page's cluster view — what the agent knows,
// grouped by topic. Empty until a clustering run (consolidation or `memory cluster`) has occurred.
func handleMemoryClustersListControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID := stringFromPatch(cmd.Patch, "request_id")
	if deps.Store == nil {
		return controlErrorWithRequest("memory.clusters.list.error", "store_unavailable", "memory store is not available", nil, requestID)
	}
	clusters, err := deps.Store.ListClusters(ctx)
	if err != nil {
		return controlErrorWithRequest("memory.clusters.list.error", "list_failed", err.Error(), nil, requestID)
	}
	views := make([]map[string]any, 0, len(clusters))
	for _, c := range clusters {
		views = append(views, map[string]any{"id": c.ID, "label": c.Label, "size": c.Size})
	}
	return ServerMessage{
		Type:      "memory.clusters.list.response",
		Data:      map[string]any{"request_id": requestID, "clusters": views},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
