// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// chatDownloadStallTimeout bounds INACTIVITY, not total duration: a download is abandoned
// only after this long with NO progress. A healthy multi-GB (or multi-tens-of-GB) GGUF over
// a slow link installs no matter how long it takes, while a truly stalled fetch is still
// reaped. It replaces a fixed 30-minute TOTAL deadline that killed large but healthy
// downloads mid-stream, leaving big models effectively un-installable via the UI.
const chatDownloadStallTimeout = 5 * time.Minute

// chatDownloadStallCheckInterval is how often the stall watchdog samples download activity.
const chatDownloadStallCheckInterval = 15 * time.Second

// chatHostActivateTimeout bounds the runtime chat-sidecar restart triggered after an
// install/enable so the request path can't hang on a stuck stop-and-wait.
const chatHostActivateTimeout = 60 * time.Second

// chatDownloadHTTPClient is the client for catalog-install downloads. It carries no
// per-request Timeout on purpose: the download is bounded by a no-progress stall watchdog
// (chatDownloadStallTimeout), so a long-but-progressing fetch is not killed mid-stream.
func chatDownloadHTTPClient() *http.Client { return &http.Client{} }

// chatDownloadProgress is the live state of a dashboard-initiated catalog install, so
// the Models page can show a download progress bar instead of a silent
// pin-and-wait-for-restart. The terminal states (done/failed) PERSIST until the next
// start() so the UI keeps surfacing "restart to activate" / the failure reason rather
// than the bar silently clearing (no-silent-failures).
type chatDownloadProgress struct {
	Repo    string
	File    string
	Pct     int    // 0-100
	Status  string // "downloading" | "done" | "failed"
	Err     string // failure reason when Status=="failed"
	Started int64  // unix seconds at start, for the UI elapsed-time counter
}

// chatDownloadRegistry tracks the single active (or last) catalog-install download.
// Process-global (one daemon); only one chat model installs at a time, so a single
// slot — not a per-model map — is the right shape, and a second concurrent install is
// rejected at start().
type chatDownloadRegistry struct {
	mu     sync.Mutex
	cur    *chatDownloadProgress
	cancel context.CancelFunc // aborts the in-flight download (stall watchdog or explicit cancel)
	queue  []queuedDownload   // pending downloads to start when the active one finishes
}

// queuedDownload is a model download waiting behind the active one. The running
// download's goroutine starts the next queued item on completion — so queued (and
// cancel-and-replace) downloads are serialized through the single install slot rather
// than racing it.
type queuedDownload struct {
	spec llm.GGUFSpec
	pin  core.GGUFSpecConfig
}

var chatDownloads = &chatDownloadRegistry{}

// start marks a download as in flight, replacing any prior (done/failed) entry. It
// returns false if a download is already running, so the caller rejects the duplicate.
func (r *chatDownloadRegistry) start(repo, file string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil && r.cur.Status == "downloading" {
		return false
	}
	r.cur = &chatDownloadProgress{Repo: repo, File: file, Status: "downloading", Started: time.Now().Unix()}
	return true
}

// progress advances the bar for the running download.
func (r *chatDownloadRegistry) progress(pct int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil && r.cur.Status == "downloading" {
		r.cur.Pct = pct
	}
}

// fail marks the download failed, keeping the entry so the UI surfaces the reason.
func (r *chatDownloadRegistry) fail(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil {
		r.cur.Status = "failed"
		r.cur.Err = reason
	}
}

// done marks the download complete (model pinned); persists so the UI shows the
// "restart to activate" reminder until the next install or daemon restart.
func (r *chatDownloadRegistry) done() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil {
		r.cur.Status = "done"
		r.cur.Pct = 100
	}
}

// setCancel records the in-flight download's cancel func so an explicit operator cancel can
// abort it (the stall watchdog holds the same func directly).
func (r *chatDownloadRegistry) setCancel(cancel context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancel = cancel
}

// cancelActive aborts the running download, if any, marking it failed with a canceled reason so
// the UI surfaces the stop instead of a silent disappearance. Returns false when nothing is
// running. The cancel func is invoked OUTSIDE the lock: cancellation can synchronously wake the
// download goroutine, which re-enters the registry (fail()).
func (r *chatDownloadRegistry) cancelActive() bool {
	r.mu.Lock()
	if r.cur == nil || r.cur.Status != "downloading" || r.cancel == nil {
		r.mu.Unlock()
		return false
	}
	cancel := r.cancel
	r.cur.Status = "failed"
	r.cur.Err = "canceled"
	r.mu.Unlock()
	cancel()
	return true
}

// active reports whether a download is currently in flight.
func (r *chatDownloadRegistry) active() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur != nil && r.cur.Status == "downloading"
}

// enqueue appends a download to the pending queue and returns its 1-based position.
func (r *chatDownloadRegistry) enqueue(spec llm.GGUFSpec, pin core.GGUFSpecConfig) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.queue = append(r.queue, queuedDownload{spec: spec, pin: pin})
	return len(r.queue)
}

// dequeue pops the front of the pending queue, if any. The active download's goroutine
// calls this on completion to start the next queued download — so the single install
// slot is handed off serially rather than raced.
func (r *chatDownloadRegistry) dequeue() (queuedDownload, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.queue) == 0 {
		return queuedDownload{}, false
	}
	item := r.queue[0]
	r.queue = r.queue[1:]
	return item, true
}

// snapshot returns the active/last download state (plus any queued downloads) for the
// local-runtime topic, or nil when no install has run this process. The UI renders the
// progress bar, a cancel action, the queued list, the "restart to activate" reminder,
// or the failure reason from this.
func (r *chatDownloadRegistry) snapshot() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur == nil {
		return nil
	}
	queued := make([]map[string]any, 0, len(r.queue))
	for _, q := range r.queue {
		queued = append(queued, map[string]any{"repo": q.spec.Repo, "file": q.spec.File})
	}
	return map[string]any{
		"repo":       r.cur.Repo,
		"file":       r.cur.File,
		"pct":        r.cur.Pct,
		"status":     r.cur.Status,
		"error":      r.cur.Err,
		"started_at": r.cur.Started,
		"queued":     queued,
	}
}
