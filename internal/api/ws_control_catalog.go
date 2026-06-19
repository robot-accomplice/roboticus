// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/hfcatalog"
)

// handleCatalogSearchControl runs a read-only HuggingFace GGUF search for the Models
// page Catalog tab. On-demand (a control, not a topic): the user types a query and
// the response carries the hits. Install (download + SHA verification) is a separate
// control.
func handleCatalogSearchControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	query := strings.TrimSpace(stringFromPatch(cmd.Patch, "query"))
	if query == "" {
		return controlErrorWithRequest("models.catalog.search.error", "missing_query", "a search query is required", nil, requestID)
	}
	results, err := hfcatalog.Search(ctx, nil, query, 24)
	if err != nil {
		return controlErrorWithRequest("models.catalog.search.error", "search_failed", err.Error(), nil, requestID)
	}
	items := make([]map[string]any, 0, len(results))
	for _, m := range results {
		items = append(items, map[string]any{"repo": m.Repo, "downloads": m.Downloads, "likes": m.Likes})
	}
	return ServerMessage{
		Type:      "models.catalog.search.response",
		Data:      map[string]any{"request_id": requestID, "query": query, "results": items},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
