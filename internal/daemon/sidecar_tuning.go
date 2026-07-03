package daemon

import (
	"roboticus/internal/core"
	"roboticus/internal/hardware"
)

// Mechanic-owned llama.cpp host-adaptive tuning. The daemon still APPLIES the
// resolved args at launch, but the DERIVATION (RAM-sized context window,
// backend-gated flash-attention) lives here as pure, host-snapshot-driven
// functions so the mechanic can report the same tuning it would run and so the
// logic is deterministically testable without depending on the real host. Every
// knob keeps the project's 0/nil = AUTO contract: an explicit operator value
// always wins, AUTO derives from the hardware snapshot.

const (
	// chatCtxFloor is the smallest context window the auto-derivation will pick. A
	// real interactive agent prompt (system + memory + the mandatory tool floor +
	// history) runs ~13-14k tokens, so a tiny window rejects real turns with HTTP 400
	// "exceeds context size"; the floor keeps even a RAM-tight host on a window that
	// loads rather than one that 400s every turn. Rounded to ctxSizeStep. Shared with
	// the autonomic mechanic's memory-pressure repair via core so they cannot drift.
	chatCtxFloor = core.LocalChatHostCtxFloor
	// chatCtxCeiling is the cap for ample-RAM hosts: the prior fixed default. It fits
	// the observed prompts with reply headroom while keeping the KV-cache footprint
	// ~half of a 32k window (32k on a 14B-class model OOMs a 16GB host, the
	// bundled-default target). Auto never exceeds it.
	chatCtxCeiling = chatCtxSize
	// ctxRefRAMGiB is the reference RAM at which the auto-derivation reaches the
	// ceiling: a 14B-Q4 model (~8 GiB resident) plus a 16384-token KV cache (~2-3 GiB)
	// plus OS/headroom fits a 16 GiB host, the bundled-default target. Below it the
	// window scales down linearly with available RAM; at/above it the window caps.
	ctxRefRAMGiB = 16
	// ctxSizeStep keeps derived windows on a clean boundary (llama.cpp KV cache is
	// allocated in blocks; an odd window buys nothing). The floor/ceiling are multiples.
	ctxSizeStep = core.LocalChatHostCtxStep
	bytesPerGiB = 1 << 30
	// reasoningBudgetFloor is the smallest AUTO thinking-token budget: enough for a short
	// chain-of-thought while still leaving answer headroom on a RAM-tight ctx window.
	reasoningBudgetFloor = 512
	// reasoningBudgetDivisor sets the AUTO thinking budget to ctxSize/8, a conservative
	// share so reasoning cannot crowd out the answer within the window. It is the safe
	// anti-runaway default, tuned per-model via models.local_chat_host.reasoning_budget.
	reasoningBudgetDivisor = 8
	// reasoningBudgetUnlimited is the llama-server sentinel for "no thinking cap".
	reasoningBudgetUnlimited = -1
	// defaultRepeatPenalty is the mild AUTO anti-repetition penalty for the bundled chat
	// sidecar: high enough to break the weak-model phrase-repetition degeneration (the
	// token-level half of the "quiet confidence storm" loop-cure), low enough not to hurt
	// coherence on a capable model. 1.0 = disabled; the operator tunes per-model.
	defaultRepeatPenalty = 1.1
)

// deriveRepeatPenalty resolves the chat sidecar's --repeat-penalty. An explicit operator
// knob (>0) always wins (1.0 to disable, >1.0 to strengthen); AUTO (0) applies the mild
// anti-repetition default so a weak local model cannot degenerate into phrase repetition.
func deriveRepeatPenalty(knob float64) float64 {
	if knob > 0 {
		return knob
	}
	return defaultRepeatPenalty
}

// deriveReasoningBudget resolves the chat sidecar's --reasoning-budget (max thinking
// tokens). An explicit operator knob (>0) always wins; a NEGATIVE knob means UNLIMITED
// (-1, the llama-server sentinel, restoring pre-cap behavior); AUTO (0) derives a
// conservative finite cap from the resolved ctx window so a thinking model cannot spend
// the whole window on reasoning_content and finish with an empty answer.
func deriveReasoningBudget(knob, ctxSize int) int {
	if knob > 0 {
		return knob
	}
	if knob < 0 {
		return reasoningBudgetUnlimited
	}
	if budget := ctxSize / reasoningBudgetDivisor; budget > reasoningBudgetFloor {
		return budget
	}
	return reasoningBudgetFloor
}

// deriveChatCtxSize resolves the chat sidecar's --ctx-size. An explicit operator
// knob (>0) always wins. AUTO (knob 0) sizes the window from totalRAMBytes: linear
// in available RAM up to ctxRefRAMGiB, clamped to [chatCtxFloor, chatCtxCeiling] and
// snapped to ctxSizeStep, so a RAM-tight host shrinks the KV-cache footprint instead
// of OOM-killing the sidecar while an ample host gets the full window. A zero/unknown
// RAM probe degrades to the floor (conservative), never to an oversized window.
func deriveChatCtxSize(knob int, totalRAMBytes uint64) int {
	if knob > 0 {
		return knob
	}
	ramGiB := float64(totalRAMBytes) / bytesPerGiB
	scaled := int(ramGiB / ctxRefRAMGiB * chatCtxCeiling)
	scaled = scaled / ctxSizeStep * ctxSizeStep // snap down to a clean boundary
	if scaled < chatCtxFloor {
		return chatCtxFloor
	}
	if scaled > chatCtxCeiling {
		return chatCtxCeiling
	}
	return scaled
}

// resolveFlashAttn decides whether to pass llama.cpp --flash-attn. An explicit
// operator knob (non-nil) always wins. AUTO (nil) enables flash-attention ONLY on a
// backend where the bundled binary supports it reliably — macOS Metal, which is built
// into the bundled CPU binary and ships a working flash-attn kernel. It is fail-safe
// OFF everywhere else (Vulkan's flash-attn path is not reliable across the
// cross-vendor device matrix and CAN fail the sidecar's launch; plain CPU gains little
// and an unsupported backend that refuses --flash-attn surfaces only as a start
// failure), so an unknown/unsupported host degrades to the working baseline rather
// than a sidecar that won't start.
func resolveFlashAttn(knob *bool, gpu hardware.GPUBackend) bool {
	if knob != nil {
		return *knob
	}
	return gpu == hardware.GPUBackendMetal
}

// fullGPUOffloadLayers requests every model layer on the GPU. llama.cpp clamps it to
// the model's actual layer count, so it is the idiomatic "offload all layers" value.
const fullGPUOffloadLayers = 999

// resolveGpuLayers decides --n-gpu-layers. An explicit operator knob (>0) always wins.
// In AUTO (0) it requests FULL offload only where offload actually happens, and 0
// (flag omitted, CPU) otherwise. This is load-bearing for Vulkan: unlike Metal (which
// the bundled CPU binary full-offloads when the flag is omitted), the Vulkan
// llama-server defaults to 0 layers (CPU) unless --n-gpu-layers is set EXPLICITLY, so a
// provisioned GPU binary would otherwise run at CPU speed. It requests offload for
// Vulkan ONLY when the GPU binary is actually bundled — when it is absent the CPU
// binary serves and must never receive a GPU flag it cannot honor.
func resolveGpuLayers(knob int, gpu hardware.GPUBackend, gpuBinaryBundled bool) int {
	if knob > 0 {
		return knob
	}
	switch gpu {
	case hardware.GPUBackendMetal:
		return fullGPUOffloadLayers
	case hardware.GPUBackendVulkan:
		if gpuBinaryBundled {
			return fullGPUOffloadLayers
		}
		return 0
	default:
		return 0
	}
}

// ChatHostTuning is the host-adaptive llama.cpp chat-sidecar tuning the mechanic
// OWNS and reports: the RAM-derived context window and the backend-gated
// flash-attention decision, plus whether each was operator-overridden (so the
// mechanic can show "auto" vs a pinned value). It is the public, read-only view of
// the same derivation resolveChatTuning launches with.
type ChatHostTuning struct {
	CtxSize                 int
	CtxSizeOverride         bool
	FlashAttn               bool
	FlashAttnOverride       bool
	GpuLayers               int
	GpuLayersOverride       bool
	ReasoningBudget         int
	ReasoningBudgetOverride bool
	RepeatPenalty           float64
	RepeatPenaltyOverride   bool
}

// DescribeChatHostTuning resolves the host-adaptive chat tuning for a given config +
// host assessment, for the mechanic's report. It applies the exact same derivation
// the daemon launches with (deriveChatCtxSize / resolveFlashAttn), so the mechanic
// reports what the host WOULD run, never a divergent guess.
func DescribeChatHostTuning(cfg *core.Config, a hardware.Assessment) ChatHostTuning {
	lh := cfg.Models.LocalChatHost
	ctxSize := deriveChatCtxSize(lh.CtxSize, a.TotalRAMBytes)
	return ChatHostTuning{
		CtxSize:                 ctxSize,
		CtxSizeOverride:         lh.CtxSize > 0,
		FlashAttn:               resolveFlashAttn(lh.FlashAttn, a.GPU),
		FlashAttnOverride:       lh.FlashAttn != nil,
		GpuLayers:               resolveGpuLayers(lh.GpuLayers, a.GPU, a.GPUBinaryBundled),
		GpuLayersOverride:       lh.GpuLayers > 0,
		ReasoningBudget:         deriveReasoningBudget(lh.ReasoningBudget, ctxSize),
		ReasoningBudgetOverride: lh.ReasoningBudget != 0,
		RepeatPenalty:           deriveRepeatPenalty(lh.RepeatPenalty),
		RepeatPenaltyOverride:   lh.RepeatPenalty > 0,
	}
}
