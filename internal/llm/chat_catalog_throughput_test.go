package llm

import "testing"

// Speed-aware auto-pick (whichllm): a model that FITS RAM is only selected when the backend
// can run it at interactive speed. Pins the cross-platform verdict measured 2026-07-08.
func TestSelectChatModelContendedThroughput(t *testing.T) {
	const G = uint64(1) << 30
	cases := []struct {
		name    string
		ram     uint64
		profile HostUsageProfile
		frac    float64
		wantID  string
	}{
		// M4-base (Metal 0.5): the 7B is prefill-bound (~50s/turn) -> pin to the 8GB Phi tier.
		{"m4base metal shared", 16 * G, HostProfileShared, 0.5, "phi-3.5-mini"},
		// Even DEDICATED, Metal is slow -> still capped at Phi (throughput, not contention, binds).
		{"m4base metal dedicated", 16 * G, HostProfileDedicated, 0.5, "phi-3.5-mini"},
		// Discrete GPU (1.0): unchanged from the contention pick — 32GB shared -> 7B.
		{"discrete gpu 32 shared", 32 * G, HostProfileShared, 1.0, "qwen2.5-7b"},
		// Discrete GPU dedicated 32GB -> 14B (RAM is the only constraint on a fast GPU).
		{"discrete gpu 32 dedicated", 32 * G, HostProfileDedicated, 1.0, "qwen2.5-14b"},
		// CPU (0.2): even 32GB stays at the floor — larger tiers are unusable on CPU. Named via
		// FloorChatModel, not by ID: the property under test is "throughput pins this to the
		// floor", which must survive a change of which model the floor is.
		{"cpu 32", 32 * G, HostProfileShared, 0.2, FloorChatModel().ID},
	}
	for _, c := range cases {
		if got := SelectChatModelContendedThroughput(c.ram, c.profile, c.frac).ID; got != c.wantID {
			t.Errorf("%s: got %s, want %s", c.name, got, c.wantID)
		}
	}
	// No regression: fraction 1.0 (fast discrete GPU) must equal the existing contention pick.
	for _, ram := range []uint64{8 * G, 16 * G, 32 * G, 64 * G} {
		a := SelectChatModelContendedThroughput(ram, HostProfileShared, 1.0).ID
		b := SelectChatModelContended(ram, HostProfileShared).ID
		if a != b {
			t.Errorf("fraction 1.0 must not change the pick at %dGB: %s vs %s", ram/G, a, b)
		}
	}
}
