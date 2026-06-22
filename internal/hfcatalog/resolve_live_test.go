package hfcatalog

import (
	"context"
	"strings"
	"testing"
)

// TestResolve_Live validates the resolver against the real HF API for a known
// GGUF repo. It skips (not fails) when the network is unavailable or HF changed,
// so offline CI stays green while online runs get real coverage.
func TestResolve_Live(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live HF resolve in -short mode")
	}
	r, err := Resolve(context.Background(), nil, "bartowski/Qwen2.5-1.5B-Instruct-GGUF")
	if err != nil {
		t.Skipf("HF unreachable or repo changed: %v", err)
	}
	if !strings.HasSuffix(strings.ToLower(r.File), ".gguf") {
		t.Errorf("resolved file is not a .gguf: %q", r.File)
	}
	if len(r.SHA256) != 64 {
		t.Errorf("content sha256 not resolved (got %d chars): %q", len(r.SHA256), r.SHA256)
	}
	if r.Revision == "" {
		t.Error("commit revision not resolved")
	}
	if r.Size <= 0 {
		t.Errorf("size not resolved: %d", r.Size)
	}
	if r.Quant != "Q4_K_M" {
		t.Logf("note: preferred quant not Q4_K_M, got %q (%s)", r.Quant, r.File)
	}
}
