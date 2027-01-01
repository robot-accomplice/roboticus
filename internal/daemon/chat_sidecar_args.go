// Code organization: chat-sidecar llama-server invocation-argument builder, split from
// chat_sidecar.go by responsibility (~500-line cap). The resolved chatSidecarTuning and
// its shared constants live in chat_sidecar.go / sidecar_tuning.go; this file only turns a
// resolved tuning into the concrete argv.
package daemon

import (
	"strconv"
	"strings"

	"roboticus/internal/llm"
)

func chatLlamaServerArgs(ggufPath string, port int, t chatSidecarTuning) []string {
	slots := llm.SidecarChatSlots
	args := []string{
		"--model", ggufPath,
		"--ctx-size", strconv.Itoa(t.CtxSize * slots),
		"--batch-size", strconv.Itoa(t.BatchSize),
		"--ubatch-size", strconv.Itoa(t.UbatchSize),
		"--parallel", strconv.Itoa(slots),
		"--threads", strconv.Itoa(t.Threads),
		"--host", llm.SidecarHost,
		"--port", strconv.Itoa(port),
		// --jinja applies each GGUF's EMBEDDED chat template (Qwen ChatML / Llama / Ministral
		// [INST] / Gemma <start_of_turn> / ...) via minja, instead of llama.cpp's limited
		// built-in template detection, which silently mis-handles non-chatml templates and
		// produces a malformed prompt -> garbage -> a canned giveup. Makes the bundled host
		// model-portable across template families.
		"--jinja",
	}
	// --reasoning-budget bounds a "thinking" model's reasoning tokens so it cannot spend
	// the whole ctx window on reasoning_content and finish with an EMPTY answer
	// (finish_reason=length, content_len=0 — the observed ~62s empty pass). llama-server's
	// three generation knobs (--reasoning-budget, --n-predict, per-request max_tokens) all
	// default to unbounded, so with --jinja enabling thinking a hybrid model runs to n_ctx.
	// The paired --reasoning-budget-message is injected before the end-of-thinking tag when
	// the cap is hit, forcing a graceful final answer instead of a hard cut. Non-thinking
	// models emit no reasoning, so the cap is a no-op for them. -1 (unlimited) is emitted
	// explicitly only when the operator opts out of the cap. A zero (unresolved) budget
	// omits the flag entirely so a raw tuning never accidentally passes 0 (= disable
	// thinking); resolveChatTuning always resolves AUTO to a positive cap or -1.
	if t.ReasoningBudget != 0 {
		args = append(args, "--reasoning-budget", strconv.Itoa(t.ReasoningBudget))
		if t.ReasoningBudget > 0 {
			args = append(args, "--reasoning-budget-message", chatReasoningBudgetMessage)
		}
	}
	// --repeat-penalty is the token-level anti-repetition default: it breaks the weak-model
	// phrase-repetition degeneration behind the group "quiet confidence storm" without
	// hurting a capable model at the mild AUTO value. A zero (unresolved) tuning omits it;
	// resolveChatTuning always resolves AUTO to defaultRepeatPenalty.
	if t.RepeatPenalty > 0 {
		args = append(args, "--repeat-penalty", strconv.FormatFloat(t.RepeatPenalty, 'f', -1, 64))
	}
	// GpuLayers 0 = AUTO: omit --n-gpu-layers so llama.cpp applies its own default
	// (full offload where Metal/CUDA/ROCm/Vulkan is present). A positive value CAPS it.
	if t.GpuLayers > 0 {
		args = append(args, "--n-gpu-layers", strconv.Itoa(t.GpuLayers))
	}
	// FlashAttn is mechanic-derived (resolveFlashAttn): on only where the bundled
	// binary supports it (Metal) or the operator forced it on, fail-safe off otherwise.
	// llama-server REQUIRES a value: --flash-attn <on|off|auto> (a bare --flash-attn
	// errors "expected value for argument" and the chat host never starts). Emit the
	// resolved decision explicitly — "off" is load-bearing because the binary now
	// DEFAULTS to "auto", which would enable flash-attn on the very backends
	// resolveFlashAttn deliberately turned it off for.
	if t.FlashAttn {
		args = append(args, "--flash-attn", "on")
	} else {
		args = append(args, "--flash-attn", "off")
	}
	return appendExtraArgs(args, t.ExtraArgs)
}

// appendExtraArgs appends non-empty operator-configured CLI arguments to an external
// application's argv without shell interpolation.
func appendExtraArgs(args, extra []string) []string {
	for _, a := range extra {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			args = append(args, trimmed)
		}
	}
	return args
}
