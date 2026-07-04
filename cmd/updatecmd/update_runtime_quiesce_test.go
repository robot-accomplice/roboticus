package updatecmd

import (
	"errors"
	"testing"
)

// On non-Windows the extract runs directly: overwriting a running binary is safe
// (inode semantics), so quiescing the daemon's sidecars would be a needless
// bounce. Quiesce/resume must NOT be called.
func TestExtractEmbedderRuntimeQuiescing_NonWindowsExtractsDirectly(t *testing.T) {
	quiesceCalled, resumeCalled, extractCalled := false, false, false
	err := extractEmbedderRuntimeQuiescing(
		"linux",
		func() ([]string, error) { quiesceCalled = true; return nil, nil },
		func() error { resumeCalled = true; return nil },
		func() error { extractCalled = true; return nil },
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !extractCalled {
		t.Error("extract must run")
	}
	if quiesceCalled || resumeCalled {
		t.Error("non-Windows must not quiesce/resume the daemon")
	}
}

// On Windows with a reachable daemon: quiesce first, extract, then resume — and
// resume MUST run even when the extract fails, so a failed upgrade never strands
// the sidecars down.
func TestExtractEmbedderRuntimeQuiescing_WindowsResumesEvenOnExtractError(t *testing.T) {
	order := []string{}
	extractErr := errors.New("extract boom")
	err := extractEmbedderRuntimeQuiescing(
		"windows",
		func() ([]string, error) { order = append(order, "quiesce"); return []string{"embedder"}, nil },
		func() error { order = append(order, "resume"); return nil },
		func() error { order = append(order, "extract"); return extractErr },
	)
	if !errors.Is(err, extractErr) {
		t.Fatalf("extract error must propagate, got %v", err)
	}
	if len(order) != 3 || order[0] != "quiesce" || order[1] != "extract" || order[2] != "resume" {
		t.Fatalf("must quiesce -> extract -> resume, got %v", order)
	}
}

// On Windows where quiesce fails (daemon unreachable, or an older daemon without
// the capability): fall back to a direct extract, and do NOT resume (nothing was
// quiesced). The extract still runs so the upgrade proceeds (BUG 1 keeps a
// still-locked extract non-fatal).
func TestExtractEmbedderRuntimeQuiescing_WindowsQuiesceFailureFallsBackToDirect(t *testing.T) {
	resumeCalled, extractCalled := false, false
	err := extractEmbedderRuntimeQuiescing(
		"windows",
		func() ([]string, error) { return nil, errors.New("daemon unreachable") },
		func() error { resumeCalled = true; return nil },
		func() error { extractCalled = true; return nil },
	)
	if err != nil {
		t.Fatalf("quiesce failure must not fail the extract: %v", err)
	}
	if !extractCalled {
		t.Error("extract must still run when quiesce fails")
	}
	if resumeCalled {
		t.Error("resume must NOT run when nothing was quiesced")
	}
}
