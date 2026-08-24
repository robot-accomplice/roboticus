package llm

import "testing"

// Speed must follow ACTIVE parameters, not file size.
//
// THE DEFECT THIS CLOSES (KOP-18 (#249)): the selector's prior is "bigger file = slower", which holds for
// dense models and is wrong for a mixture-of-experts. Qwen3-30B-A3B is 17.3 GB on disk -- larger than
// every dense entry in the catalog -- and measurably OUTRUNS the 4.4 GB 7B (~22 tok/s against ~7-10),
// because only ~3B of its 30B parameters run per token. Ranking it by file size would make the
// fastest local model available score as the slowest.
//
// Driven through selectWeightedFrom, the metascore scorer shared by both the RAM-tier weighted
// pick (SelectChatModelWeighted) and the backend-aware setup pick. The public
// SelectChatModelWeighted is dense-only -- a MoE is auto-selected only on a confirmed shared-memory
// backend -- so the KOP-18 (#249) speed axis is exercised at the scorer, the one place both picks route a MoE
// through. Candidates are the fitting, size-ascending set the callers pass in.
func TestSelectWeightedFrom_SpeedFollowsActiveParamsNotFileSize(t *testing.T) {
	candidates := []ChatModel{
		{ID: "dense-7b", MinRAMBytes: 8 * GiB, GGUF: GGUFSpec{Size: 4724464025}},
		{ID: "moe-30b-a3b", MinRAMBytes: 8 * GiB, GGUF: GGUFSpec{Size: 18575733555},
			ActiveParamsBillions: 3},
	}

	// Weight speed hard: the MoE has fewer ACTIVE params, so it must win despite the larger file.
	speedFirst := RoutingWeights{Speed: 1.0}
	if got := selectWeightedFrom(candidates, speedFirst); got.ID != "moe-30b-a3b" {
		t.Errorf("speed-weighted pick = %q, want the MoE: it has 3B active against the dense 7B, and "+
			"ranking on file size would call the fastest model the slowest", got.ID)
	}
}

// A dense candidate set is unaffected: with no declared active count the ordering is by size exactly
// as before, so this change cannot alter any existing recommendation.
func TestSelectWeightedFrom_DenseOrderingIsUnchanged(t *testing.T) {
	candidates := []ChatModel{
		{ID: "small", MinRAMBytes: 4 * GiB, GGUF: GGUFSpec{Size: 1073741824}},
		{ID: "mid", MinRAMBytes: 8 * GiB, GGUF: GGUFSpec{Size: 4724464025}},
		{ID: "big", MinRAMBytes: 16 * GiB, GGUF: GGUFSpec{Size: 9663676416}},
	}
	if got := selectWeightedFrom(candidates, RoutingWeights{Speed: 1.0}); got.ID != "small" {
		t.Errorf("speed-weighted dense pick = %q, want the smallest", got.ID)
	}
	if got := selectWeightedFrom(candidates, RoutingWeights{Efficacy: 1.0}); got.ID != "big" {
		t.Errorf("efficacy-weighted dense pick = %q, want the largest", got.ID)
	}
}

// Efficacy still scales with TOTAL size, not active params: a MoE's capability comes from all its
// weights even though only some run per token. Measured: the 30B-A3B scores 19/20 on the
// config-explainability sample against 14/20 for the dense 7B.
func TestSelectWeightedFrom_QualityStillFollowsTotalSize(t *testing.T) {
	candidates := []ChatModel{
		{ID: "dense-7b", MinRAMBytes: 8 * GiB, GGUF: GGUFSpec{Size: 4724464025}},
		{ID: "moe-30b-a3b", MinRAMBytes: 8 * GiB, GGUF: GGUFSpec{Size: 18575733555},
			ActiveParamsBillions: 3},
	}
	if got := selectWeightedFrom(candidates, RoutingWeights{Efficacy: 1.0}); got.ID != "moe-30b-a3b" {
		t.Errorf("efficacy-weighted pick = %q, want the MoE (30B total beats 7B total)", got.ID)
	}
}
