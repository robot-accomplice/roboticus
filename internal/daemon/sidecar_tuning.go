package daemon

import (
	"context"
	"time"

	"github.com/rs/zerolog"

	"roboticus/internal/core"
	"roboticus/internal/hardware"
	"roboticus/internal/llm"
)

// chatSidecarTuning is the resolved, config-overridable llama-server invocation
// tuning for the chat sidecar. Every value is config-driven (models.local_chat_host.*)
// with a 0=AUTO fallback to the built-in default, so nothing is hardcoded at the call
// site. Resolved once per (re)launch by resolveChatTuning.
type chatSidecarTuning struct {
	Threads         int
	CtxSize         int
	BatchSize       int
	UbatchSize      int
	GpuLayers       int
	FlashAttn       bool
	ReasoningBudget int
	RepeatPenalty   float64
	ExtraArgs       []string
}

// resolveChatTuning maps config (with its 0/nil=AUTO knobs) to the concrete
// llama-server tuning, applying the built-in defaults wherever the operator left a
// knob unset. The host-ADAPTIVE knobs (RAM-sized --ctx-size, backend-gated
// --flash-attn, VRAM-fit --n-gpu-layers) are derived from a host snapshot
// (internal/hardware), so the same derivation the daemon launches is the one the
// mechanic reports.
func resolveChatTuning(cfg *core.Config) chatSidecarTuning {
	return resolveChatTuningFor(cfg, hardware.Detect(context.Background(), cfg))
}

// resolveChatTuningFor is resolveChatTuning with the host snapshot injected, so the
// host-adaptive derivation is deterministically testable without touching the real
// machine. resolveChatTuning passes a live hardware.Detect; the mechanic passes the
// assessment it already computed.
func resolveChatTuningFor(cfg *core.Config, a hardware.Assessment) chatSidecarTuning {
	lh := cfg.Models.LocalChatHost
	ctxSize := deriveChatCtxSize(lh.CtxSize, a.TotalRAMBytes)
	// spec.Size is the (catalog-reconciled) model byte size and BundledGGUFPath is where the file lives;
	// both feed the VRAM-fit offload sizing. spec is empty when the host is not configured, in which
	// case resolveChatGpuLayers degrades to the backend default.
	spec, _ := llm.EffectiveChatHost(cfg)
	return chatSidecarTuning{
		Threads:         resolveChatThreadsFor(cfg, a, spec.Size),
		CtxSize:         ctxSize,
		BatchSize:       knobOrDefault(lh.BatchSize, chatBatchSize),
		UbatchSize:      knobOrDefault(lh.UbatchSize, chatUbatchSize),
		GpuLayers:       resolveChatGpuLayers(lh.GpuLayers, a, spec.Size, llm.BundledGGUFPath(cfg, spec), ctxSize, lh.ExtraArgs), // AUTO: VRAM-fit partial offload on a measurable discrete GPU, else full offload where it happens
		FlashAttn:       resolveFlashAttn(lh.FlashAttn, a.GPU),
		ReasoningBudget: deriveReasoningBudget(lh.ReasoningBudget, ctxSize),
		RepeatPenalty:   deriveRepeatPenalty(lh.RepeatPenalty),
		ExtraArgs:       append([]string(nil), lh.ExtraArgs...),
	}
}

// knobOrDefault returns the operator's explicit value when set (>0), else the default.
func knobOrDefault(knob, def int) int {
	if knob > 0 {
		return knob
	}
	return def
}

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
	// chatCtxCeiling is the cap for ample-RAM hosts. Shared with the AUTO derivation
	// (now core.DeriveLocalChatHostCtxSize) and the autonomic mechanic via core so they
	// cannot drift; retained here as the daemon test's expected ceiling.
	chatCtxCeiling = core.LocalChatHostCtxCeiling
	// reasoningBudgetFloor is the smallest AUTO thinking-token budget: enough for a short
	// chain-of-thought while still leaving answer headroom on a RAM-tight ctx window.
	reasoningBudgetFloor = 512
	// reasoningBudgetDivisor sets the AUTO thinking budget to ctxSize/8, a conservative
	// share so reasoning cannot crowd out the answer within the window. It is the safe
	// anti-runaway default, tuned per-model via models.local_chat_host.reasoning_budget.
	reasoningBudgetDivisor = 8
	// reasoningBudgetUnlimited is the llama-server sentinel for "no thinking cap".
	reasoningBudgetUnlimited = -1
	// defaultRepeatPenalty disables token repetition penalty by default (1.0).
	// Direct llama-server testing on GLM-4.7-Flash and Unsloth guidance for
	// GLM-4.7-Flash and Qwen3.6 show that 1.1 corrupts code and tool calls
	// (which must repeat recent tokens). Operators can still set >1.0 via
	// models.local_chat_host.repeat_penalty for a weak model that needs it (#267).
	defaultRepeatPenalty = 1.0
)

// deriveRepeatPenalty resolves the chat sidecar's --repeat-penalty. An explicit operator
// knob (>0) always wins; AUTO (0) uses defaultRepeatPenalty (1.0, disabled).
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
	// Delegates to the shared core derivation so the daemon's launch window and the
	// autonomic mechanic's memory-pressure repair reason about the identical value.
	return core.DeriveLocalChatHostCtxSize(knob, totalRAMBytes)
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
	Threads                 int
	ThreadsOverride         bool
	EmbedderThreads         int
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
// the daemon launches with (resolveChatThreadsFor / deriveChatCtxSize / resolveFlashAttn),
// so the mechanic reports what the host WOULD run, never a divergent guess.
func DescribeChatHostTuning(cfg *core.Config, a hardware.Assessment) ChatHostTuning {
	lh := cfg.Models.LocalChatHost
	ctxSize := deriveChatCtxSize(lh.CtxSize, a.TotalRAMBytes)
	spec, _ := llm.EffectiveChatHost(cfg)
	return ChatHostTuning{
		Threads:                 resolveChatThreadsFor(cfg, a, spec.Size),
		ThreadsOverride:         lh.Threads > 0,
		EmbedderThreads:         resolveEmbedderThreadsFor(a),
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

// logResolvedChatTuning emits the structured log line recording the resolved
// llama-server tuning, including repeat_penalty and reasoning_budget (#267).
func logResolvedChatTuning(logger *zerolog.Logger, tuning chatSidecarTuning, startupTimeout time.Duration, port int) {
	if logger == nil {
		return
	}
	logger.Info().
		Int("threads", tuning.Threads).
		Int("ctx_size", tuning.CtxSize).
		Int("gpu_layers", tuning.GpuLayers).
		Bool("flash_attn", tuning.FlashAttn).
		Int("reasoning_budget", tuning.ReasoningBudget).
		Float64("repeat_penalty", tuning.RepeatPenalty).
		Dur("startup_timeout", startupTimeout).
		Int("port", port).
		Msg("bundled chat host: resolved llama-server tuning (host-adaptive; override via models.local_chat_host.{threads,ctx_size,batch_size,ubatch_size,gpu_layers,flash_attn,reasoning_budget,repeat_penalty,extra_args})")
}
