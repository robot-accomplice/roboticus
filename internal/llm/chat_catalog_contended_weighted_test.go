package llm

import "testing"

// SelectChatModelContendedWeighted combines the two setup levers: the resource-sharing answer
// (profile -> contention budget) and the quality-vs-speed answer (weights). A quality preference
// never picks a smaller model than a speed preference on the same box, and a dedicated machine
// never picks a smaller model than a shared one at the same preference.
func TestSelectChatModelContendedWeighted(t *testing.T) {
	const host = 32 * GiB
	qual := RoutingWeights{Efficacy: 0.7, Speed: 0.3}
	fast := RoutingWeights{Efficacy: 0.3, Speed: 0.7}

	sharedQual := SelectChatModelContendedWeighted(host, HostProfileShared, qual)
	sharedFast := SelectChatModelContendedWeighted(host, HostProfileShared, fast)
	dediQual := SelectChatModelContendedWeighted(host, HostProfileDedicated, qual)

	// Quality >= speed size on the same (shared) box.
	if sharedQual.GGUF.Size < sharedFast.GGUF.Size {
		t.Fatalf("quality pick (%s) must not be smaller than speed pick (%s)", sharedQual.ID, sharedFast.ID)
	}
	// A dedicated 32GB box fits the 14B tier that a shared 32GB box (19.2GB budget) does not.
	if dediQual.GGUF.Size < sharedQual.GGUF.Size {
		t.Fatalf("dedicated pick (%s) must not be smaller than shared pick (%s)", dediQual.ID, sharedQual.ID)
	}
	if dediQual.ID != "qwen2.5-14b" {
		t.Fatalf("a dedicated 32GB box with a quality preference should reach the 14B, got %s", dediQual.ID)
	}
	// The shared 32GB box tops out at the 7B (the 14B's 32GiB tier exceeds the 19.2GiB budget).
	if sharedQual.ID != "qwen2.5-7b" {
		t.Fatalf("a shared 32GB box with a quality preference should select the 7B, got %s", sharedQual.ID)
	}
}
