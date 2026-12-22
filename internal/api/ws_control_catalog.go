// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/catalog"
	"kopos/internal/core"
	"kopos/internal/llm"
)

// resolveCatalogSource selects the catalog Source from the control's optional
// "source" param (empty -> HuggingFace default; "huggingbay" -> Hugging Bay), so the
// dashboard Catalog tab can browse and install from either registry through the same
// controls. An unknown source is an operator-actionable error, surfaced to the UI.
func resolveCatalogSource(cmd ControlCommand) (catalog.Source, error) {
	return catalog.ByName(strings.TrimSpace(stringFromPatch(cmd.Patch, "source")), nil)
}

// handleCatalogSearchControl runs a read-only GGUF search for the Models page
// Catalog tab against the selected source (HuggingFace by default, or Hugging Bay
// via the "source" param). On-demand (a control, not a topic): the user types a
// query and the response carries the hits. Install (download + SHA verification) is
// a separate control.
func handleCatalogSearchControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	query := strings.TrimSpace(stringFromPatch(cmd.Patch, "query"))
	if query == "" {
		return controlErrorWithRequest(wsEvtCatalogSearchError, "missing_query", "a search query is required", nil, requestID)
	}
	src, err := resolveCatalogSource(cmd)
	if err != nil {
		return controlErrorWithRequest(wsEvtCatalogSearchError, wsErrUnknownSource, err.Error(), nil, requestID)
	}
	results, err := src.Search(ctx, query, 24)
	if err != nil {
		return controlErrorWithRequest(wsEvtCatalogSearchError, "search_failed", err.Error(), nil, requestID)
	}
	items := make([]map[string]any, 0, len(results))
	for _, m := range results {
		items = append(items, map[string]any{"repo": m.Repo, "downloads": m.Downloads, "likes": m.Likes})
	}
	return ServerMessage{
		Type:      "models.catalog.search.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "query": query, "results": items},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleCatalogFilesControl lists every LFS-backed GGUF file (all quants) in a HF
// repo with its REAL on-disk size, so the Models page can show all installable
// entries and compute an accurate hardware-fit from the actual file size rather than
// guessing from the model name. Read-only; install is a separate control.
func handleCatalogFilesControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	repo := strings.TrimSpace(stringFromPatch(cmd.Patch, "repo"))
	if repo == "" {
		return controlErrorWithRequest(wsEvtCatalogFilesError, "missing_repo", "a repo is required", nil, requestID)
	}
	src, err := resolveCatalogSource(cmd)
	if err != nil {
		return controlErrorWithRequest(wsEvtCatalogFilesError, wsErrUnknownSource, err.Error(), nil, requestID)
	}
	files, err := src.ListGGUFs(ctx, repo)
	if err != nil {
		return controlErrorWithRequest(wsEvtCatalogFilesError, wsErrListFailed, err.Error(), nil, requestID)
	}
	items := make([]map[string]any, 0, len(files))
	for _, f := range files {
		item := map[string]any{"file": f.File, "quant": f.Quant, "size": f.Size}
		if gb := catalogFootprintGB(f.Size); gb > 0 {
			item["min_ram_gb"] = gb
		}
		items = append(items, item)
	}
	return ServerMessage{
		Type:      "models.catalog.files.response",
		Data:      map[string]any{wsFieldRequestID: requestID, "repo": repo, "files": items},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// catalogFootprintGB is the estimated resident RAM (whole GB, rounded up) a served
// GGUF of sizeBytes needs. It routes through the SINGLE authoritative estimator
// (llm.EstimatedFootprintForSize — weights + KV/runtime overhead) that the catalog
// fit and the mechanic model-fit already use, so the Models page renders the same
// number instead of re-deriving it with a divergent client-side multiplier. Returns
// 0 for an unknown size (callers omit the field rather than show a fabricated floor).
func catalogFootprintGB(sizeBytes int64) int {
	if sizeBytes <= 0 {
		return 0
	}
	b := llm.EstimatedFootprintForSize(sizeBytes)
	return int((b + llm.GiB - 1) / llm.GiB) // ceil to whole GB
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
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	repo := strings.TrimSpace(stringFromPatch(cmd.Patch, "repo"))
	if repo == "" {
		return controlErrorWithRequest(wsEvtCatalogInstallError, "missing_repo", "a repo is required", nil, requestID)
	}
	if deps.Store == nil {
		return controlErrorWithRequest(wsEvtCatalogInstallError, wsErrStoreUnavailable, wsMsgStateStoreUnavailable, nil, requestID)
	}
	if deps.CurrentConfig() == nil {
		return controlErrorWithRequest(wsEvtCatalogInstallError, "config_unavailable", "configuration unavailable", nil, requestID)
	}
	file := strings.TrimSpace(stringFromPatch(cmd.Patch, "file"))
	src, err := resolveCatalogSource(cmd)
	if err != nil {
		return controlErrorWithRequest(wsEvtCatalogInstallError, wsErrUnknownSource, err.Error(), nil, requestID)
	}
	var resolved catalog.GGUF
	if file != "" {
		resolved, err = src.ResolveFile(ctx, repo, file)
	} else {
		resolved, err = src.Resolve(ctx, repo)
	}
	if err != nil {
		return controlErrorWithRequest(wsEvtCatalogInstallError, "resolve_failed", err.Error(), nil, requestID)
	}

	spec := llm.GGUFSpec{
		Repo:     resolved.Repo,
		Revision: resolved.Revision,
		File:     resolved.File,
		SHA256:   resolved.SHA256,
		Size:     resolved.Size,
		URL:      resolved.URL,
	}
	pin := core.GGUFSpecConfig{
		Repo:     resolved.Repo,
		Revision: resolved.Revision,
		File:     resolved.File,
		SHA256:   resolved.SHA256,
		Size:     resolved.Size,
		URL:      resolved.URL,
	}
	// A download is already underway: instead of silently rejecting, honor the caller's
	// on_conflict directive (from the UI prompt) or, with none, return a conflict so the UI
	// can prompt: cancel-and-replace / queue / cancel-the-new.
	onConflict := strings.TrimSpace(stringFromPatch(cmd.Patch, "on_conflict"))
	if chatDownloads.active() {
		switch onConflict {
		case "queue":
			pos := chatDownloads.enqueue(spec, pin)
			return ServerMessage{
				Type:      "models.catalog.install.queued.response",
				Data:      map[string]any{wsFieldRequestID: requestID, "repo": resolved.Repo, "file": resolved.File, "queued": true, "position": pos},
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			}
		case "replace":
			// Queue the new one, then cancel the active download — the canceled download's
			// goroutine drains the queue and starts the new one (serial hand-off; no slot race).
			chatDownloads.enqueue(spec, pin)
			chatDownloads.cancelActive()
			return ServerMessage{
				Type:      "models.catalog.install.response",
				Data:      withReplacing(catalogInstallStartedData(requestID, resolved)),
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			}
		default:
			return ServerMessage{
				Type: "models.catalog.install.conflict.response",
				Data: map[string]any{
					wsFieldRequestID: requestID,
					"requested":      map[string]any{"repo": resolved.Repo, "file": resolved.File, "quant": resolved.Quant, "size": resolved.Size},
					"active":         chatDownloads.snapshot(),
				},
				Timestamp: time.Now().UTC().Format(time.RFC3339),
			}
		}
	}

	if !startChatModelInstall(deps, spec, pin) {
		// Raced with another install between active() and start(): queue rather than drop.
		chatDownloads.enqueue(spec, pin)
		return ServerMessage{
			Type:      "models.catalog.install.queued.response",
			Data:      map[string]any{wsFieldRequestID: requestID, "repo": resolved.Repo, "file": resolved.File, "queued": true},
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		}
	}

	return ServerMessage{
		Type:      "models.catalog.install.response",
		Data:      catalogInstallStartedData(requestID, resolved),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// catalogInstallRestartRequired is true until the router gains a runtime add-target seam.
// Installing a model re-pins the chat host, but the router and the Service provider map are
// built once at boot, so the new model is not routable until the daemon restarts (KOP-411).
const catalogInstallRestartRequired = true

// catalogInstallStartedData is the one response body for an install that began downloading.
func catalogInstallStartedData(requestID string, resolved catalog.GGUF) map[string]any {
	return map[string]any{
		wsFieldRequestID:       requestID,
		"repo":                 resolved.Repo,
		"file":                 resolved.File,
		"quant":                resolved.Quant,
		"size":                 resolved.Size,
		"downloading":          true,
		wsFieldRestartRequired: catalogInstallRestartRequired,
	}
}

// withReplacing marks a started-install body as replacing an active download.
func withReplacing(data map[string]any) map[string]any {
	data["replacing"] = true
	return data
}

// handleCatalogInstallCancelControl cancels the in-flight chat-model download on operator
// request. The stall watchdog already reaps a stalled fetch; this is the explicit cancel. It
// reports canceled=false honestly when no download is running (no silent no-op).
func handleCatalogInstallCancelControl(cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	return ServerMessage{
		Type: "models.catalog.install.cancel.response",
		Data: map[string]any{
			wsFieldRequestID: requestID,
			"canceled":       chatDownloads.cancelActive(),
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// runDownloadStallWatchdog cancels a download that records NO progress for stallTimeout. It
// samples every checkInterval and returns when the download finishes (dlCtx canceled), so it
// never leaks. lastProgressNanos is the UnixNano of the most recent progress (updated by the
// download's onProgress callback); onStall runs once just before cancellation so the caller
// can record the reason. Extracted from the install goroutine to be unit-testable.
func runDownloadStallWatchdog(dlCtx context.Context, cancel context.CancelFunc, lastProgressNanos *atomic.Int64, stallTimeout, checkInterval time.Duration, onStall func()) {
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-dlCtx.Done():
			return
		case <-ticker.C:
			if time.Since(time.Unix(0, lastProgressNanos.Load())) > stallTimeout {
				onStall()
				cancel()
				return
			}
		}
	}
}

// startChatModelInstall downloads a chat GGUF with a live progress bar (streamed via the
// local-runtime snapshot), pins it as the local chat host ONLY after it SHA-verifies, then
// activates it at runtime by restarting the chat sidecar — so the model goes live with no
// daemon restart. Shared by the catalog (BYO-GGUF) install and the curated Local-runtime
// Enable so both get the bar + live activation. Returns false if a download is already in
// progress (the caller rejects the duplicate). Requires deps.CurrentConfig() + deps.Store.
func startChatModelInstall(deps WSHandlerDeps, spec llm.GGUFSpec, pin core.GGUFSpecConfig) bool {
	// One install at a time: a second concurrent download is rejected so two fetches
	// can't race the same chat-host GGUF path or interleave the pin.
	if !chatDownloads.start(spec.Repo, spec.File) {
		return false
	}
	cfg, store, bus, restart := deps.CurrentConfig(), deps.Store, deps.Bus, deps.RestartChatSidecar
	notify := func() {
		if bus != nil {
			bus.NotifyTopicChanged(TopicLocalRuntime)
		}
	}
	notify()

	// Fire-and-forget: the caller returns immediately and the local-runtime snapshot
	// streams the bar. The goroutine uses a background (daemon-lifetime) context, not the
	// request ctx which dies on return, bounded by a no-progress stall watchdog so a stalled
	// fetch is reaped while a healthy long download is never killed mid-stream.
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				chatDownloads.fail("download panicked")
				notify()
				log.Error().Interface("panic", rec).Str("repo", spec.Repo).Msg("chat-model-install: panic in background download")
			}
			// Hand the single install slot to the next queued download, if any. Runs on
			// EVERY terminal path (success, failure, panic, operator cancel), which is how
			// queued and cancel-and-replace downloads start serially instead of racing the
			// slot. Recursion is safe: startChatModelInstall spawns a new goroutine.
			if next, ok := chatDownloads.dequeue(); ok {
				startChatModelInstall(deps, next.spec, next.pin)
			}
		}()
		dlCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		chatDownloads.setCancel(cancel)
		dest := llm.BundledGGUFPath(cfg, spec)
		lastPct := -1
		var lastNotify time.Time
		var lastProgressNanos atomic.Int64
		lastProgressNanos.Store(time.Now().UnixNano())
		onProgress := func(written, total int64) {
			lastProgressNanos.Store(time.Now().UnixNano())
			if total <= 0 {
				return
			}
			pct := int(written * 100 / total)
			if pct == lastPct {
				return
			}
			lastPct = pct
			chatDownloads.progress(pct)
			// Throttle UI pushes: the event bus is non-blocking and DROPS events when a
			// subscriber can't keep up, so pushing ~1/percent floods it and the bar jumps
			// 0->100. Push at most ~2.5/s (plus always the terminal 100%); the registry
			// already holds the latest pct, so each push carries the current value.
			now := time.Now()
			if pct >= 100 || now.Sub(lastNotify) >= 400*time.Millisecond {
				lastNotify = now
				notify()
			}
		}
		// Stall watchdog: abandon the download only after chatDownloadStallTimeout with NO
		// progress (not a fixed total deadline), so a healthy large GGUF installs no matter how
		// long it takes (runDownloadStallWatchdog; unit-tested for cancel-on-stall + no-leak).
		go runDownloadStallWatchdog(dlCtx, cancel, &lastProgressNanos,
			chatDownloadStallTimeout, chatDownloadStallCheckInterval, func() {
				chatDownloads.fail("download stalled (no progress for " + chatDownloadStallTimeout.String() + ")")
				notify()
			})
		if valid, roErr := llm.EnsureGGUFCacheWritable(cfg, spec); roErr != nil {
			chatDownloads.fail(roErr.Error())
			notify()
			log.Warn().Err(roErr).Str("repo", spec.Repo).Str("file", spec.File).Msg("chat-model-install: refused (read-only shared GGUF cache)")
			return
		} else if !valid {
			if err := llm.ProvisionGGUF(dlCtx, spec, dest, chatDownloadHTTPClient(), nil, onProgress); err != nil {
				chatDownloads.fail(err.Error())
				notify()
				log.Warn().Err(err).Str("repo", spec.Repo).Str("file", spec.File).Msg("chat-model-install: background download failed")
				return
			}
		}
		if _, err := core.SetLocalChatHostModel(context.Background(), store, pin, llm.SidecarChatProviderName); err != nil {
			chatDownloads.fail("downloaded but failed to pin: " + err.Error())
			notify()
			log.Warn().Err(err).Str("repo", spec.Repo).Msg("chat-model-install: pin after download failed")
			return
		}
		chatDownloads.done()
		notify()
		// Activate the freshly-installed model at runtime — swap the chat sidecar behind
		// the stable loopback route so it goes live with NO daemon restart. Best-effort:
		// if activation fails the model still binds on the next restart (the pin is
		// written), so it is not a hard failure of the install.
		if restart != nil {
			rctx, rcancel := context.WithTimeout(context.Background(), chatHostActivateTimeout)
			if rerr := restart(rctx); rerr != nil {
				log.Warn().Err(rerr).Str("repo", spec.Repo).Msg("chat-model-install: pinned but live activation failed; will bind on next restart")
			} else {
				log.Info().Str("repo", spec.Repo).Str("file", spec.File).Msg("chat-model-install: downloaded, pinned, and activated live (no daemon restart)")
			}
			rcancel()
		} else {
			log.Info().Str("repo", spec.Repo).Str("file", spec.File).Msg("chat-model-install: downloaded + pinned; restart to activate")
		}
	}()
	return true
}
