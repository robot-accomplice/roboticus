// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/core"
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

// handleCatalogFilesControl lists every LFS-backed GGUF file (all quants) in a HF
// repo with its REAL on-disk size, so the Models page can show all installable
// entries and compute an accurate hardware-fit from the actual file size rather than
// guessing from the model name. Read-only; install is a separate control.
func handleCatalogFilesControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	repo := strings.TrimSpace(stringFromPatch(cmd.Patch, "repo"))
	if repo == "" {
		return controlErrorWithRequest("models.catalog.files.error", "missing_repo", "a repo is required", nil, requestID)
	}
	files, err := hfcatalog.ListGGUFs(ctx, nil, repo)
	if err != nil {
		return controlErrorWithRequest("models.catalog.files.error", "list_failed", err.Error(), nil, requestID)
	}
	items := make([]map[string]any, 0, len(files))
	for _, f := range files {
		items = append(items, map[string]any{"file": f.File, "quant": f.Quant, "size": f.Size})
	}
	return ServerMessage{
		Type:      "models.catalog.files.response",
		Data:      map[string]any{"request_id": requestID, "repo": repo, "files": items},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleCatalogInstallControl installs a HuggingFace GGUF: it resolves the repo (and,
// if a specific file is given, that exact quant — otherwise it prefers Q4_K_M) to a
// SHA-pinned spec (commit revision + LFS content hash) and pins it as the local chat
// host via the canonical core.SetLocalChatHostModel — the same mechanism as the
// Local-runtime Enable action, just with a resolved arbitrary spec instead of a
// curated catalog id (the BYO-GGUF path). The bundled sidecar downloads +
// SHA-verifies it on the next start, so the response flags restart_required. (An
// arbitrary HF model has no other activation path, so install pins rather than
// orphaning the download.)
func handleCatalogInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	repo := strings.TrimSpace(stringFromPatch(cmd.Patch, "repo"))
	if repo == "" {
		return controlErrorWithRequest("models.catalog.install.error", "missing_repo", "a repo is required", nil, requestID)
	}
	if deps.Store == nil {
		return controlErrorWithRequest("models.catalog.install.error", "store_unavailable", "state store unavailable", nil, requestID)
	}
	file := strings.TrimSpace(stringFromPatch(cmd.Patch, "file"))
	var resolved hfcatalog.ResolvedGGUF
	var err error
	if file != "" {
		resolved, err = hfcatalog.ResolveFile(ctx, nil, repo, file)
	} else {
		resolved, err = hfcatalog.Resolve(ctx, nil, repo)
	}
	if err != nil {
		return controlErrorWithRequest("models.catalog.install.error", "resolve_failed", err.Error(), nil, requestID)
	}
	if _, err := core.SetLocalChatHostModel(ctx, deps.Store, core.GGUFSpecConfig{
		Repo:     resolved.Repo,
		Revision: resolved.Revision,
		File:     resolved.File,
		SHA256:   resolved.SHA256,
		Size:     resolved.Size,
	}); err != nil {
		return controlErrorWithRequest("models.catalog.install.error", "install_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicLocalRuntime)
	}
	return ServerMessage{
		Type: "models.catalog.install.response",
		Data: map[string]any{
			"request_id":       requestID,
			"repo":             resolved.Repo,
			"file":             resolved.File,
			"quant":            resolved.Quant,
			"size":             resolved.Size,
			"restart_required": true,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
