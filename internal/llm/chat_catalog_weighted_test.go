package llm

import "testing"

// SelectChatModelWeighted must honor the operator's metascore weights — that is the point
// of the weighting. Default (quality-heavy) keeps the largest fitting tier; a speed/cost
// profile shifts to a smaller one; zero weights fall back to the hardware-max.
func TestSelectChatModelWeighted_HonorsWeights(t *testing.T) {
	const bigRAM = uint64(64) << 30 // fits every tier
	largest := SelectChatModel(bigRAM)

	if got := SelectChatModelWeighted(bigRAM, DefaultRoutingWeights()); got.ID != largest.ID {
		t.Errorf("default (quality) weights should recommend the largest fitting tier %q, got %q", largest.ID, got.ID)
	}
	if got := SelectChatModelWeighted(bigRAM, RoutingWeights{}); got.ID != largest.ID {
		t.Errorf("zero weights should fall back to hardware-max %q, got %q", largest.ID, got.ID)
	}

	speedy := RoutingWeights{Efficacy: 0.05, Cost: 0.45, Speed: 0.45, Availability: 0.05}
	got := SelectChatModelWeighted(bigRAM, speedy)
	if got.ID == largest.ID || got.GGUF.Size >= largest.GGUF.Size {
		t.Errorf("speed/cost-weighted profile should recommend a SMALLER tier than %q (size %d), got %q (size %d)",
			largest.ID, largest.GGUF.Size, got.ID, got.GGUF.Size)
	}
}
