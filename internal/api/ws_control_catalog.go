// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/hfcatalog"
	"roboticus/internal/llm"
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
// SHA-pinned spec (commit revision + LFS content hash), then DOWNLOADS it immediately
// in the background with a live progress bar (via the local-runtime topic), and pins
// it as the local chat host only AFTER the download SHA-verifies — so a failed fetch
// leaves no broken pin. This is the BYO-GGUF path: the same canonical
// core.SetLocalChatHostModel as the Local-runtime Enable action, with a resolved
// arbitrary spec instead of a curated id.
//
// The download lands at the exact path the chat sidecar reads (llm.BundledGGUFPath),
// so the next restart finds the hash-valid file present and only binds it — fast, no
// re-download. Binding stays restart-gated because the router is built once at boot
// and has no runtime add-target seam; hence the response flags restart_required.
func handleCatalogInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch["request_id"].(string)
	repo := strings.TrimSpace(stringFromPatch(cmd.Patch, "repo"))
	if repo == "" {
		return controlErrorWithRequest("models.catalog.install.error", "missing_repo", "a repo is required", nil, requestID)
	}
	if deps.Store == nil {
		return controlErrorWithRequest("models.catalog.install.error", "store_unavailable", "state store unavailable", nil, requestID)
	}
	if deps.Config == nil {
		return controlErrorWithRequest("models.catalog.install.error", "config_unavailable", "configuration unavailable", nil, requestID)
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

	// One install at a time: a second concurrent download is rejected so two fetches
	// can't race the same chat-host GGUF path or interleave the pin.
	if !chatDownloads.start(resolved.Repo, resolved.File) {
		return controlErrorWithRequest("models.catalog.install.error", "already_downloading",
			"a model download is already in progress", nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicLocalRuntime)
	}

	spec := llm.GGUFSpec{
		Repo:     resolved.Repo,
		Revision: resolved.Revision,
		File:     resolved.File,
		SHA256:   resolved.SHA256,
		Size:     resolved.Size,
	}
	pin := core.GGUFSpecConfig{
		Repo:     resolved.Repo,
		Revision: resolved.Revision,
		File:     resolved.File,
		SHA256:   resolved.SHA256,
		Size:     resolved.Size,
	}
	cfg, store, bus := deps.Config, deps.Store, deps.Bus
	notify := func() {
		if bus != nil {
			bus.NotifyTopicChanged(TopicLocalRuntime)
		}
	}

	// Fire-and-forget: the control returns immediately and the local-runtime snapshot
	// streams the bar. The goroutine uses a background (daemon-lifetime) context, not
	// the request ctx which dies on return, bounded by chatDownloadTimeout so a stalled
	// fetch is reaped rather than leaking.
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				chatDownloads.fail("download panicked")
				notify()
				log.Error().Interface("panic", rec).Str("repo", spec.Repo).Msg("catalog-install: panic in background download")
			}
		}()
		dlCtx, cancel := context.WithTimeout(context.Background(), chatDownloadTimeout)
		defer cancel()
		dest := llm.BundledGGUFPath(cfg, spec)
		lastPct := -1
		onProgress := func(written, total int64) {
			if total <= 0 {
				return
			}
			pct := int(written * 100 / total)
			if pct == lastPct {
				return
			}
			lastPct = pct
			chatDownloads.progress(pct)
			notify()
		}
		if err := llm.ProvisionGGUF(dlCtx, spec, dest, chatDownloadHTTPClient(), nil, onProgress); err != nil {
			chatDownloads.fail(err.Error())
			notify()
			log.Warn().Err(err).Str("repo", spec.Repo).Str("file", spec.File).Msg("catalog-install: background download failed")
			return
		}
		if _, err := core.SetLocalChatHostModel(context.Background(), store, pin); err != nil {
			chatDownloads.fail("downloaded but failed to pin: " + err.Error())
			notify()
			log.Warn().Err(err).Str("repo", spec.Repo).Msg("catalog-install: pin after download failed")
			return
		}
		chatDownloads.done()
		notify()
		log.Info().Str("repo", spec.Repo).Str("file", spec.File).Msg("catalog-install: downloaded + pinned; restart to activate")
	}()

	return ServerMessage{
		Type: "models.catalog.install.response",
		Data: map[string]any{
			"request_id":       requestID,
			"repo":             resolved.Repo,
			"file":             resolved.File,
			"quant":            resolved.Quant,
			"size":             resolved.Size,
			"downloading":      true,
			"restart_required": true,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}
