// Package localruntimeview builds the dashboard Models page "Local runtime"
// snapshot: which local engines are active, the bundled chat-host configuration,
// and the RAM-tiered chat-model catalog with per-tier hardware fit plus the tier
// recommended for the detected hardware. It grounds the recommendation in real
// host resources (hostsampler.Sample) and the real curated catalog
// (llm.ChatCatalog), never model guesswork — the same facts the local-model
// advisor tool uses.
package localruntimeview

import (
	"context"
	"fmt"
	"runtime"

	"roboticus/internal/core"
	hostsampler "roboticus/internal/hostresources/sampler"
	"roboticus/internal/llm"
)

const gib = 1024 * 1024 * 1024

// chatSidecarHealthy is the SidecarStatus.Chat value that means the chat sidecar is
// actually serving requests. It mirrors proc.StateHealthy.String(); the status crosses
// the daemon->view boundary as a plain string, so the view matches the stable contract
// rather than importing the proc state type.
const chatSidecarHealthy = "healthy"

// SidecarStatus carries the live supervisor state of the bundled sidecars. It is
// injected by the daemon (the api layer cannot reach the supervisor directly);
// nil outside the daemon, in which case the snapshot omits live runtime state.
type SidecarStatus struct {
	Chat     string
	Embedder string
	// Whisper is the bundled speech-to-text sidecar's state: a proc state name while
	// it is supervised, "unprovisioned"/"blocked" when it is enabled but could not
	// start, and "" when it is not configured at all.
	Whisper string
}

// ReadLocalRuntime assembles the Local runtime snapshot from config + the curated
// catalog + detected host resources. sidecar may be nil (live state omitted). weights are
// the operator's metascore routing weights: the hardware recommendation honors them (a
// quality-weighted profile favors a larger tier, a speed/cost-weighted one a smaller),
// rather than blindly suggesting the biggest model that fits.
func ReadLocalRuntime(ctx context.Context, cfg *core.Config, sidecar *SidecarStatus, weights llm.RoutingWeights) map[string]any {
	if cfg == nil {
		return map[string]any{"error": "config unavailable", "tiers": []any{}}
	}

	snap := hostsampler.Sample(ctx)
	ram := snap.MemoryTotalBytes
	recommended := llm.SelectChatModelWeighted(ram, weights)
	// recommendedReason states WHY this tier is suggested — never present a recommendation
	// without its rationale. It contrasts the weighted pick against the hardware-max (the
	// largest tier that fits) to surface how the operator's metascore weights shaped it.
	hardwareMax := llm.SelectChatModel(ram)
	var recommendedReason string
	switch {
	case ram == 0:
		recommendedReason = "Hardware wasn't detected, so the floor model (runs anywhere) is suggested. Adjust by enabling any tier below."
	case recommended.ID == hardwareMax.ID:
		recommendedReason = "Your routing weights favor quality, so the largest tier that fits your hardware is recommended."
	default:
		recommendedReason = "Your routing weights favor speed and lower running cost, so a smaller, faster tier is recommended even though a larger one fits your hardware."
	}
	host := cfg.Models.LocalChatHost
	// A tier is actually USABLE only when the host is enabled AND its sidecar process is
	// serving (healthy) right now — not merely configured. chatHealthy is the live signal;
	// it gates "serving" (the "active" badge) so the UI can never claim a model is active
	// while the sidecar is disabled, still starting, or crashed.
	chatHealthy := sidecar != nil && sidecar.Chat == chatSidecarHealthy

	// Identify the currently-pinned tier by content SHA (the tamper-evident key).
	currentID := ""
	for _, m := range llm.ChatCatalog() {
		if host.GGUF.SHA256 != "" && m.GGUF.SHA256 == host.GGUF.SHA256 {
			currentID = m.ID
			break
		}
	}

	catalog := llm.ChatCatalog()
	tiers := make([]map[string]any, 0, len(catalog))
	for _, m := range catalog {
		tiers = append(tiers, map[string]any{
			"id":          m.ID,
			"label":       m.Label,
			"repo":        m.GGUF.Repo,
			"file":        m.GGUF.File,
			"size_bytes":  m.GGUF.Size,
			"size_gb":     fmt.Sprintf("%.1f", float64(m.GGUF.Size)/gib),
			"min_ram_gb":  fmt.Sprintf("%.0f", float64(m.MinRAMBytes)/gib),
			"fits":        m.FitsRAM(ram),
			"recommended": m.ID == recommended.ID,
			// "current": pinned + enabled — suppresses the redundant Enable button for the
			// configured tier (and lets the row show "starting" while the sidecar comes up).
			"current": m.ID == currentID && host.Enable,
			// "serving": the configured tier AND the sidecar is healthy — the only state
			// that earns the "active" badge, because only then is the model actually usable.
			"serving": m.ID == currentID && host.Enable && chatHealthy,
		})
	}

	out := map[string]any{
		"embedding_engine": string(llm.EffectiveEmbeddingEngine(cfg)),
		"chat_host": map[string]any{
			"enabled":      host.Enable,
			"serving":      host.Enable && chatHealthy,
			"current_id":   currentID,
			"current_repo": host.GGUF.Repo,
			"current_file": host.GGUF.File,
		},
		// LittleLamb constrained-call backstop — a tool-calling helper that rides the
		// bundled chat sidecar. Opt-in (enable_constrained_caller); only "serving" when
		// the chat host it rides is healthy. Surfaced so the UI can show whether the
		// tool sidecar is enabled and operational (it was previously invisible).
		"tool_caller": map[string]any{
			"enabled": host.ConstrainedCallerActive(),
			"serving": host.ConstrainedCallerActive() && chatHealthy,
		},
		"hardware": map[string]any{
			"ram_detected": ram > 0,
			"ram_total_gb": fmt.Sprintf("%.0f", float64(ram)/gib),
			"cpu_count":    runtime.NumCPU(),
			// Apple Silicon shares one memory pool, so the RAM-based recommendation IS
			// the binding constraint. On split-memory systems (a discrete GPU) VRAM is
			// usually the real limit, so the UI must caveat the RAM-based pick rather
			// than present it as definitively "recommended for your hardware".
			"unified_memory": runtime.GOOS == "darwin" && runtime.GOARCH == "arm64",
		},
		"recommended_id":     recommended.ID,
		"recommended_reason": recommendedReason,
		"tiers":              tiers,
	}
	if sidecar != nil {
		out["sidecar"] = map[string]any{
			"chat":        sidecar.Chat,
			"embedder":    sidecar.Embedder,
			"whisper":     sidecar.Whisper,
			"tool_caller": host.ConstrainedCallerActive() && chatHealthy,
		}
	}
	return out
}
