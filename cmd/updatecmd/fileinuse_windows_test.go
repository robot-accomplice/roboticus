//go:build windows

package updatecmd

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// TestRuntimeExtractFailure_TransientLockIsNotFatal_Windows is the Windows counterpart of
// the non-Windows ETXTBSY test in update_runtime_fileinuse_test.go: it proves the same
// transient-vs-broken classification and fatal-vs-warning gate, but drives it with the
// Windows in-use errno (ERROR_SHARING_VIOLATION) the running daemon's open handle produces.
func TestRuntimeExtractFailure_TransientLockIsNotFatal_Windows(t *testing.T) {
	// A genuine failure (corrupt asset / bad extractor) stays fail-loud.
	broken := runtimeExtractFailure(errors.New("archive corrupt: unexpected EOF"))
	if !errors.Is(broken, errRuntimeArtifactBroken) {
		t.Fatalf("a non-lock extract failure must be tagged broken (fail-loud), got %v", broken)
	}

	// A sharing-violation (the DLL is held open by the running Roboticus) must NOT be
	// tagged broken — it is retryable after `roboticus daemon stop`.
	lockErr := &os.PathError{Op: "open", Path: "embedder\\bin\\llama-server.exe", Err: errorSharingViolation}
	if !isFileInUseErr(lockErr) {
		t.Fatalf("ERROR_SHARING_VIOLATION must be recognized as an in-use lock")
	}
	transient := runtimeExtractFailure(lockErr)
	if errors.Is(transient, errRuntimeArtifactBroken) {
		t.Fatalf("an in-use lock must NOT be tagged broken (retryable after a stop), got %v", transient)
	}
	if !strings.Contains(transient.Error(), "daemon stop") {
		t.Fatalf("the transient-lock error must give the actionable stop-and-retry hint, got %q", transient)
	}

	// The other Windows in-use errnos are recognized too.
	for _, errno := range []error{errorLockViolation, errorAccessDenied} {
		if !isFileInUseErr(&os.PathError{Op: "open", Path: "x", Err: errno}) {
			t.Fatalf("errno %v must be recognized as an in-use lock", errno)
		}
	}

	// The fatal-vs-warning gate: a transient lock never fails the upgrade; a broken runtime does.
	if runtimeRefreshError(nil, transient, nil, nil) != nil {
		t.Fatalf("a transient embedder lock must not fail the upgrade")
	}
	if runtimeRefreshError(nil, broken, nil, nil) == nil {
		t.Fatalf("a genuinely broken embedder runtime must fail the upgrade")
	}
}
