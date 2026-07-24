//go:build !windows

// This test classifies the in-use lock via the Unix ETXTBSY errno, so it is gated to
// non-Windows. The Windows in-use errnos (sharing/lock/access-denied) and the same
// transient-vs-broken gate are covered by fileinuse_windows_test.go.

package updatecmd

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
)

// TestRuntimeExtractFailure_TransientLockIsNotFatal proves the v1.3.11 Windows-upgrade
// fix: a runtime extraction blocked by an in-use file (the running daemon holds the
// binary) is a TRANSIENT, retryable failure, not a broken artifact — so the upgrade
// warns and continues (embeddings degrade to the n-gram floor) instead of aborting.
func TestRuntimeExtractFailure_TransientLockIsNotFatal(t *testing.T) {
	// A genuine failure (corrupt asset / bad extractor) stays fail-loud.
	broken := runtimeExtractFailure(errors.New("archive corrupt: unexpected EOF"))
	if !errors.Is(broken, errRuntimeArtifactBroken) {
		t.Fatalf("a non-lock extract failure must be tagged broken (fail-loud), got %v", broken)
	}

	// An in-use lock (ETXTBSY on this non-Windows build; the Windows build maps the
	// sharing-violation / access-denied errnos the same way) must NOT be tagged broken.
	lockErr := &os.PathError{Op: "open", Path: "embedder/bin/llama-server", Err: syscall.ETXTBSY}
	if !isFileInUseErr(lockErr) {
		t.Fatalf("ETXTBSY must be recognized as an in-use lock")
	}
	transient := runtimeExtractFailure(lockErr)
	if errors.Is(transient, errRuntimeArtifactBroken) {
		t.Fatalf("an in-use lock must NOT be tagged broken (it is retryable after a stop), got %v", transient)
	}
	if !strings.Contains(transient.Error(), "daemon stop") {
		t.Fatalf("the transient-lock error must give the actionable stop-and-retry hint, got %q", transient)
	}

	// And the fatal-vs-warning gate: runtimeRefreshError fails the upgrade only for a
	// BROKEN embedder/voice runtime, never for a transient lock.
	if runtimeRefreshError(nil, transient, nil, nil, nil) != nil {
		t.Fatalf("a transient embedder lock must not fail the upgrade")
	}
	if runtimeRefreshError(nil, broken, nil, nil, nil) == nil {
		t.Fatalf("a genuinely broken embedder runtime must fail the upgrade")
	}
}
