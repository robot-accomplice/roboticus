package browser

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// TestRecoverStaleRef_Guards pins the decision logic of the stale-ref auto-recovery: it only fires on a
// stale-ref failure, and if the re-read itself cannot run it returns the original error rather than
// masking it. The successful-recovery path (re-read succeeds, fresh refs attached) needs a live CDP
// WebSocket and is covered by the functional-gate end-to-end run, not here.
func TestRecoverStaleRef_Guards(t *testing.T) {
	// A non-running browser: cdpReadPage cannot dial CDP, so any recovery attempt must fall back to the
	// original result untouched (never swallow the failure, never claim a fresh read it did not get).
	b := &Browser{nav: newNavProvenance()}

	// A successful action is returned verbatim (no spurious re-read).
	ok := ActionResult{Action: ActionClick, Success: true, Data: json.RawMessage(`{"clicked":true}`)}
	if got := b.recoverStaleRef(context.Background(), ok); !got.Success || string(got.Data) != string(ok.Data) {
		t.Errorf("successful action must pass through unchanged; got %+v", got)
	}

	// A non-stale failure (e.g. a navigation error) is not a stale ref: pass it through, do not re-read.
	other := ActionResult{Action: ActionClick, Success: false, Error: "navigation refused: some other reason"}
	if got := b.recoverStaleRef(context.Background(), other); got.Error != other.Error {
		t.Errorf("non-stale failure must pass through; got %+v", got)
	}

	// A stale-ref failure whose re-read cannot run (browser not started) keeps the ORIGINAL stale error,
	// rather than fabricating a recovery message with no fresh refs behind it.
	stale := ActionResult{Action: ActionClick, Success: false, Error: staleRefError}
	got := b.recoverStaleRef(context.Background(), stale)
	if got.Error != staleRefError {
		t.Errorf("stale failure with a failed re-read must keep the original error; got %q", got.Error)
	}
	if strings.Contains(got.Error, "re-read for you") {
		t.Error("must not claim a successful re-read when the re-read failed")
	}
}
