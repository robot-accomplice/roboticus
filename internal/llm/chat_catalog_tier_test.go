package llm

import "testing"

// minDenseTierFootprintNumer/Denom express how CONSERVATIVE a dense RAM tier must be relative to
// the model's own estimated resident footprint: at least 2.5x. An integer ratio keeps the check
// exact (no float drift), matching chatModelRuntimeOverheadNumer/Denom.
//
// The multiple is not invented for this test; it is what the reviewed tiers already are. Phi-3.5-
// mini sits at 2.87x its footprint, the 7B at 2.93x, the 14B at 3.06x, and the catalog comments
// say so in words ("the catalog MinRAM tiers are already conservative -- the 14B's tier is 32GiB vs
// its ~11GiB resident"). 2.5 is the floor below that band, so the check pins the property the
// tiers were built on without demanding a number no entry actually hits.
const (
	minDenseTierFootprintNumer = 5
	minDenseTierFootprintDenom = 2
)

// A declared RAM tier is a HARDWARE-FIT CLAIM shown to the operator (the advisor tool and the
// runtime view both print MinRAMBytes as "min RAM"), so it must be a property of the WEIGHTS, not
// of the catalog slot the entry happens to occupy.
//
// The defect this pins: the floor slot's 4GiB tier was written for the retired Qwen2.5-1.5B, and
// when the 3B was promoted into that slot it inherited the number. The same GGUF -- same repo,
// revision, sha256 and size -- had been declared to need 8GiB as an eval candidate, so the catalog
// claimed a machine could host weights the same repository elsewhere said it could not. A tier at
// 1.78x its own footprint is also the swap-thrashing case TestSelectChatModelContended describes:
// on a 4GiB shared host the contention budget is 2.4GiB against a 2.25GiB resident footprint, which
// is no headroom at all.
func TestChatModelCatalog_DenseTiersAreConservativeAboutTheirOwnWeights(t *testing.T) {
	for _, m := range denseChatModels() {
		footprint := m.EstimatedFootprintBytes()
		if footprint == 0 {
			t.Fatalf("%s has no estimable footprint (size %d)", m.ID, m.GGUF.Size)
		}
		if m.MinRAMBytes*minDenseTierFootprintDenom < footprint*minDenseTierFootprintNumer {
			t.Errorf("%s declares a %d-byte RAM tier for a %d-byte resident footprint (%.2fx); a dense tier must be at least %.1fx its own weights, or the hardware-fit claim promises a host that will swap",
				m.ID, m.MinRAMBytes, footprint,
				float64(m.MinRAMBytes)/float64(footprint),
				float64(minDenseTierFootprintNumer)/float64(minDenseTierFootprintDenom))
		}
	}
}

// The MoE is exempt from the dense multiple ON PURPOSE and is checked on its own terms, so the
// exemption cannot become a hole. It shares the 14B's 32GiB tier at only ~1.5x its file size
// because a mixture-of-experts carries almost no KV growth over its weights (measured ~18.75GB
// steady resident for an 18.56GB file). What must still hold is the fit claim itself: a SHARED
// host at the declared tier must hold those resident weights inside its contention budget.
func TestChatModelCatalog_MoETierHoldsItsResidentWeights(t *testing.T) {
	moe := 0
	for _, m := range chatModelCatalog {
		if !m.isMoE() {
			continue
		}
		moe++
		budget := contentionAwareRAM(m.MinRAMBytes, HostProfileShared)
		if budget < uint64(m.GGUF.Size) {
			t.Errorf("%s declares a %d-byte tier whose shared-host budget %d cannot hold its %d bytes of resident weights",
				m.ID, m.MinRAMBytes, budget, m.GGUF.Size)
		}
	}
	if moe == 0 {
		t.Skip("no MoE entry in the catalog")
	}
}
