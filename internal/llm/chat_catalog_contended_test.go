package llm

import "testing"

// Contention-aware RAM-fit: the catalog tiers are 1.5B@4GiB, phi-3.5-mini@8GiB,
// 7B@16GiB, 14B@32GiB. WHY this matters: SelectChatModel(total) picks the 14B on a
// 32GB box, which swapped into timeouts once the user's ~9GB app pile was live. The
// SHARED profile reserves headroom so a shared desktop right-sizes down.
func TestSelectChatModelContended(t *testing.T) {
	cases := []struct {
		name     string
		totalGiB uint64
		profile  HostUsageProfile
		wantID   string
	}{
		// THE FIX: 32GB shared must drop the 14B (swapper) for the 7B (0.6*32=19.2GiB
		// clears the 7B's 16GiB tier, not the 14B's 32GiB tier).
		{"32GB shared avoids the 14B swapper", 32, HostProfileShared, "qwen2.5-7b"},
		// A dedicated 32GB box (no app pile) may use the 14B — its MinRAM tier already reserves.
		{"32GB dedicated allows the 14B", 32, HostProfileDedicated, "qwen2.5-14b"},
		// 16GB shared -> phi-3.5-mini (0.6*16=9.6GiB clears the 8GiB tier, not 16GiB).
		{"16GB shared reserves down to phi-3.5-mini", 16, HostProfileShared, "phi-3.5-mini"},
		{"16GB dedicated allows the 7B", 16, HostProfileDedicated, "qwen2.5-7b"},
		// Undetected RAM still resolves to the floor (no crash, something runnable).
		{"undetected RAM -> floor", 0, HostProfileShared, "qwen2.5-1.5b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SelectChatModelContended(tc.totalGiB*GiB, tc.profile)
			if got.ID != tc.wantID {
				t.Fatalf("%dGB %v -> %s, want %s", tc.totalGiB, tc.profile, got.ID, tc.wantID)
			}
		})
	}
	// The load-bearing calibration: the shared budget must be below the 14B's tier on 32GB.
	if b := contentionAwareRAM(32*GiB, HostProfileShared); b >= 32*GiB {
		t.Fatalf("shared budget %d must be < the 14B's 32GiB tier", b)
	}
}
