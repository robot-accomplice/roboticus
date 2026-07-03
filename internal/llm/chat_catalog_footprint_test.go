package llm

import "testing"

// The footprint-fit primitive fits a model to MEASURED available RAM (the mechanic's contended
// budget), not the coarse total-RAM tier. It must: estimate a resident footprint above the raw
// GGUF size, pick the largest model whose footprint fits, and always fall back to the floor.
func TestSelectChatModelForAvailableRAM(t *testing.T) {
	catalog := ChatCatalog()
	floor := catalog[0]

	// Footprint is the weights plus overhead — strictly larger than the file size.
	for _, m := range catalog {
		if got := m.EstimatedFootprintBytes(); got <= uint64(m.GGUF.Size) {
			t.Fatalf("%s footprint %d must exceed GGUF size %d", m.ID, got, m.GGUF.Size)
		}
	}

	// A tiny budget yields the floor (something runnable beats nothing).
	if got := SelectChatModelForAvailableRAM(1 << 20); got.ID != floor.ID {
		t.Fatalf("a 1MB budget must fall back to the floor, got %s", got.ID)
	}

	// A budget that fits the 7B's footprint (~5.85GB) but not the 14B's (~11.2GB) selects the 7B.
	sevenB, ok := ChatModelByID("qwen2.5-7b")
	if !ok {
		t.Fatal("qwen2.5-7b must be in the catalog")
	}
	fourteenB, _ := ChatModelByID("qwen2.5-14b")
	budget := (sevenB.EstimatedFootprintBytes() + fourteenB.EstimatedFootprintBytes()) / 2
	if got := SelectChatModelForAvailableRAM(budget); got.ID != "qwen2.5-7b" {
		t.Fatalf("a budget between the 7B and 14B footprints must select the 7B, got %s", got.ID)
	}

	// A huge budget selects the largest catalog model.
	if got := SelectChatModelForAvailableRAM(1 << 40); got.ID != catalog[len(catalog)-1].ID {
		t.Fatalf("an ample budget must select the largest model, got %s", got.ID)
	}

	// RankChatModelsForBudget marks fit per model against the same budget, floor first.
	ranked := RankChatModelsForBudget(budget)
	if len(ranked) != len(catalog) || ranked[0].Model.ID != floor.ID {
		t.Fatalf("ranking must cover the catalog floor-first, got %+v", ranked)
	}
	for _, r := range ranked {
		if r.Model.ID == "qwen2.5-14b" && r.Fits {
			t.Fatal("the 14B must be marked NOT fitting a between-footprints budget")
		}
		if r.Model.ID == "qwen2.5-7b" && !r.Fits {
			t.Fatal("the 7B must be marked fitting a between-footprints budget")
		}
	}
}
