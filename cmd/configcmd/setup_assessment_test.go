package configcmd

import (
	"bufio"
	"strings"
	"testing"

	"roboticus/internal/hardware"
	"roboticus/internal/llm"
)

// When the hardware supports a model larger than the floor, the bootstrap prompt asks three
// jargon-free questions (sharing -> profile, quality-vs-speed -> weights) and recommends the
// model that fits those answers. Enter at the final prompt installs the recommendation, 'f'
// installs the floor, 'n' declines. The choice must map to the right spec, never silently the wrong one.
func TestPromptLocalChatModel_OffersAndHonorsRecommended(t *testing.T) {
	const host = 64 * 1024 * 1024 * 1024 // 64 GB -> above the floor, so the 3-question flow runs
	floor := llm.FloorChatModel()
	if llm.SelectChatModel(host).ID == floor.ID {
		t.Skip("single-tier catalog: no larger-than-floor recommendation to offer")
	}
	// A discrete GPU (NVIDIA) — a machine that can actually RUN the larger tier fast, so the
	// throughput-aware pick (below) recommends it. On a slow backend (Metal/CPU) the same RAM
	// would be capped to a smaller model; that speed-aware logic is unit-tested in internal/llm.
	a := hardware.Assessment{TotalRAMBytes: host, GPU: hardware.GPUBackendVulkan, GPUVendor: hardware.GPUVendorNVIDIA}

	// "shared + smart" -> the largest model fitting the contended, throughput-aware budget;
	// Enter installs it. Inputs in order: resource-sharing, use-case, quality-vs-speed, final choice.
	want := llm.SelectChatModelContendedWeightedThroughput(host, llm.HostProfileShared, modelPreferenceWeights(true), hardware.BackendThroughputFraction(a.GPU, a.GPUVendor))
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("shared\nchats\nsmart\n\n")), a); got == nil || got.File != want.GGUF.File {
		t.Fatalf("Enter must install the recommended model %q, got %+v", want.GGUF.File, got)
	}
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("shared\nchats\nfast\nf\n")), a); got == nil || got.File != floor.GGUF.File {
		t.Fatalf("'f' must install the floor %q, got %+v", floor.GGUF.File, got)
	}
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("shared\nchats\nfast\nn\n")), a); got != nil {
		t.Fatalf("'n' must decline (nil), got %+v", got)
	}
}

// On a low-RAM host the recommendation equals the floor, so the prompt collapses to the
// simple yes/no: Enter installs the floor, an explicit no declines.
func TestPromptLocalChatModel_FloorOnlyWhenRecommendationIsFloor(t *testing.T) {
	floor := llm.FloorChatModel()
	a := hardware.Assessment{RecommendedChatModel: floor}
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("\n")), a); got == nil || got.File != floor.GGUF.File {
		t.Fatalf("Enter must install the floor %q, got %+v", floor.GGUF.File, got)
	}
	if got := promptLocalChatModel(bufio.NewScanner(strings.NewReader("no\n")), a); got != nil {
		t.Fatalf("declining must return nil, got %+v", got)
	}
}
