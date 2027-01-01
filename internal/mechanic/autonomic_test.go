package mechanic

import (
	"testing"

	"roboticus/internal/core"
)

// concludeMemoryPressure must fire ONLY on a sustained, corroborated pattern and must
// never recommend a window below the floor. These cases pin the CONCLUDE + RECOMMEND
// contract: it aggregates the framework's own recorded diagnoses, requires both enough
// unstable turns and real swap, and reduces exactly one KV-cache step.
func TestConcludeMemoryPressure(t *testing.T) {
	sat := ResourceDiagnosis{ResourceInstability: true, SwapUsedPercent: 60}

	// Sustained instability + high swap, ample window -> recommend one step down.
	rec := concludeMemoryPressure([]ResourceDiagnosis{sat, sat, sat}, 16384)
	if rec == nil {
		t.Fatal("sustained saturation must produce a recommendation")
	}
	if rec.ProposedCtxSize != 16384-core.LocalChatHostCtxStep {
		t.Fatalf("proposed ctx = %d, want %d", rec.ProposedCtxSize, 16384-core.LocalChatHostCtxStep)
	}
	if rec.ReasonCode != autonomicMemorySaturationReason || rec.Evidence == "" {
		t.Fatalf("recommendation must carry reason + evidence, got %+v", rec)
	}

	// Too few unstable turns -> no conclusion (a blip is not a trend).
	if concludeMemoryPressure([]ResourceDiagnosis{sat, sat}, 16384) != nil {
		t.Fatal("fewer than the minimum saturated turns must not conclude")
	}

	// Sustained instability but negligible swap -> not memory saturation.
	lowSwap := ResourceDiagnosis{ResourceInstability: true, SwapUsedPercent: 1}
	if concludeMemoryPressure([]ResourceDiagnosis{lowSwap, lowSwap, lowSwap, lowSwap}, 16384) != nil {
		t.Fatal("instability without real swap must not conclude memory saturation")
	}

	// High swap but no recorded instability -> corroboration alone is not a conclusion.
	swapOnly := ResourceDiagnosis{ResourceInstability: false, SwapUsedPercent: 90}
	if concludeMemoryPressure([]ResourceDiagnosis{swapOnly, swapOnly, swapOnly}, 16384) != nil {
		t.Fatal("swap without recorded instability must not conclude")
	}

	// Already at the floor -> never recommend an un-answerable window.
	if concludeMemoryPressure([]ResourceDiagnosis{sat, sat, sat}, core.LocalChatHostCtxFloor) != nil {
		t.Fatal("at the floor there is nothing safe to reduce")
	}

	// One step above the floor -> proposal is clamped to exactly the floor.
	rec = concludeMemoryPressure([]ResourceDiagnosis{sat, sat, sat}, core.LocalChatHostCtxFloor+core.LocalChatHostCtxStep)
	if rec == nil || rec.ProposedCtxSize != core.LocalChatHostCtxFloor {
		t.Fatalf("proposal must clamp to the floor, got %+v", rec)
	}
}
