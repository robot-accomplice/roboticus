package api

import "testing"

// A second install while one is downloading must be rejected — two fetches racing the
// same chat-host GGUF path (or interleaving the pin) is the failure this guards.
func TestChatDownloadRegistry_RejectsConcurrent(t *testing.T) {
	r := &chatDownloadRegistry{}
	if !r.start("repo", "f.gguf") {
		t.Fatal("first start should succeed")
	}
	if r.start("repo2", "g.gguf") {
		t.Fatal("a second concurrent start must be rejected while one is downloading")
	}
}

// A completed download persists as a terminal "done" entry (so the UI keeps showing
// the "restart to activate" reminder rather than the bar silently clearing), yet must
// not block the next install.
func TestChatDownloadRegistry_DonePersistsButAllowsRestart(t *testing.T) {
	r := &chatDownloadRegistry{}
	r.start("repo", "f.gguf")
	r.progress(42)
	if snap := r.snapshot(); snap["status"] != "downloading" || snap["pct"].(int) != 42 {
		t.Fatalf("running snapshot wrong: %v", snap)
	}
	r.done()
	snap := r.snapshot()
	if snap["status"] != "done" || snap["pct"].(int) != 100 {
		t.Fatalf("done snapshot wrong: %v", snap)
	}
	if !r.start("repo2", "g.gguf") {
		t.Fatal("start after a terminal done must succeed")
	}
}

// A failed download keeps its reason (no-silent-failures): the UI surfaces why instead
// of the spinner clearing.
func TestChatDownloadRegistry_FailKeepsReason(t *testing.T) {
	r := &chatDownloadRegistry{}
	r.start("repo", "f.gguf")
	r.fail("hash mismatch")
	snap := r.snapshot()
	if snap["status"] != "failed" || snap["error"] != "hash mismatch" {
		t.Fatalf("failed snapshot wrong: %v", snap)
	}
}

// No install this process => no banner (nil snapshot, not an empty object).
func TestChatDownloadRegistry_EmptySnapshotNil(t *testing.T) {
	r := &chatDownloadRegistry{}
	if r.snapshot() != nil {
		t.Fatal("empty registry snapshot must be nil so the UI shows no banner")
	}
}
