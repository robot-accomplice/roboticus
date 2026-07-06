package api

import (
	"testing"

	"roboticus/internal/llm"
)

// TestCatalogFootprintGB_UsesAuthoritativeRatioNotInflated pins the catalog RAM
// estimate to the backend's single footprint estimator (weights + KV/runtime
// overhead, 1.25x the real download size) — NOT the old client-side 3.6x
// multiplier that advertised a 20 GiB Q4 download as "needs ~72 GB" and scared
// users off models they can comfortably run.
func TestCatalogFootprintGB_UsesAuthoritativeRatioNotInflated(t *testing.T) {
	got := catalogFootprintGB(int64(20) * llm.GiB) // a 20 GiB download
	if got != 25 {
		t.Fatalf("footprint for a 20 GiB file = %d GB, want 25 (1.25x); a value near 72 is the inflated 3.6x bug", got)
	}
	// Parity with the authoritative estimator, not a re-derived constant.
	wantGB := int((llm.EstimatedFootprintForSize(int64(20)*llm.GiB) + llm.GiB - 1) / llm.GiB)
	if got != wantGB {
		t.Fatalf("catalogFootprintGB diverged from llm.EstimatedFootprintForSize: %d vs %d", got, wantGB)
	}
	if catalogFootprintGB(0) != 0 {
		t.Fatalf("unknown/zero size must yield 0, not a fabricated floor")
	}
}
