package llm

import "testing"

// The blocker: SelectChatModel(32GiB) returned qwen2.5-14b, measured SLOWER (6.5 tok/s) than the
// 16GiB tier's 7B (12.5), while the qwen3-30b-a3b MoE (23.9 tok/s at 18.75GB resident) was in no
// tier at all. These tests pin the fix: on a SHARED-MEMORY backend the MoE is the auto-pick where it
// fits, and on a discrete GPU the dense pick stands. The MoE's speed advantage is real only where its
// full weights sit in the fast shared pool (fraction < 1.0), which is exactly the condition its
// measurement was taken under.
func TestSelectChatModelContendedThroughput_MoEReachedOnSharedMemory(t *testing.T) {
	const G = uint64(1) << 30
	cases := []struct {
		name    string
		ram     uint64
		profile HostUsageProfile
		frac    float64
		wantID  string
	}{
		// 32GB Metal (0.5), DEDICATED: the MoE fits (18.75GB into a 32GB box) and its active-param
		// speed clears the throughput cap the dense 14B fails -> the MoE, not the measured-slow 14B.
		{"metal 32 dedicated -> MoE", 32 * G, HostProfileDedicated, 0.5, "qwen3-30b-a3b"},
		// 32GB Metal SHARED: the MoE's 18.75GB exceeds the 19.2GB reserved budget, so it is correctly
		// excluded (swap risk under a live app pile) and the safe 7B stands.
		{"metal 32 shared -> 7B", 32 * G, HostProfileShared, 0.5, "qwen2.5-7b"},
		// Discrete GPU (1.0), DEDICATED 32GB: the MoE is skipped (separate VRAM, unmeasured) and the
		// dense 14B is kept, unchanged from before the MoE existed.
		{"discrete 32 dedicated keeps 14B", 32 * G, HostProfileDedicated, 1.0, "qwen2.5-14b"},
		// A bigger dedicated Metal box still reaches the MoE as the top eligible tier.
		{"metal 48 dedicated -> MoE", 48 * G, HostProfileDedicated, 0.5, "qwen3-30b-a3b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := SelectChatModelContendedThroughput(c.ram, c.profile, c.frac).ID; got != c.wantID {
				t.Fatalf("%s: got %s, want %s", c.name, got, c.wantID)
			}
		})
	}
}

// The SETUP pick (setup.go) goes through the weighted-throughput selector. A user who dedicates a
// 32GB Metal box to the agent and asks for quality should be installed onto the MoE -- the whole
// point of the blocker. On a discrete GPU the dense 14B is installed instead.
func TestSelectChatModelContendedWeightedThroughput_MoEIsTheSetupPick(t *testing.T) {
	const host = 32 * GiB
	qual := RoutingWeights{Efficacy: 0.7, Speed: 0.3}

	if got := SelectChatModelContendedWeightedThroughput(host, HostProfileDedicated, qual, 0.5); got.ID != "qwen3-30b-a3b" {
		t.Fatalf("dedicated 32GB Metal, quality preference should install the MoE, got %s", got.ID)
	}
	if got := SelectChatModelContendedWeightedThroughput(host, HostProfileDedicated, qual, 1.0); got.ID != "qwen2.5-14b" {
		t.Fatalf("dedicated 32GB discrete GPU should keep the dense 14B, got %s", got.ID)
	}
}

// The MoE must be a first-class, reconcilable catalog member: reachable by ID (so an operator can
// pin it and config repair can source its byte-facts) and a real pinned GGUF matching the soak
// baseline the release actually exercises.
func TestMoEIsAReconcilableCatalogModel(t *testing.T) {
	m, ok := ChatModelByID("qwen3-30b-a3b")
	if !ok {
		t.Fatal("qwen3-30b-a3b must be resolvable by ID")
	}
	if !m.isMoE() {
		t.Fatal("qwen3-30b-a3b must be marked a MoE (ActiveParamsBillions > 0)")
	}
	// The digest the release soaks (testdata/soak/baseline.toml).
	if m.GGUF.SHA256 != "6c997b8af17debdfb01d890214400ccbab00db6acc0ba8da5de1cc906c4774d0" {
		t.Fatalf("MoE pin drifted from the soak baseline digest, got %s", m.GGUF.SHA256)
	}
	if _, found := CatalogGGUFByRepoFile(m.GGUF.Repo, m.GGUF.File); !found {
		t.Fatal("MoE must be reconcilable via CatalogGGUFByRepoFile")
	}
}
