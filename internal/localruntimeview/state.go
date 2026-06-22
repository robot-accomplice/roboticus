// Package localruntimeview builds the dashboard Models page "Local runtime"
// snapshot: which local engines are active, the bundled chat-host configuration,
// and the RAM-tiered chat-model catalog with per-tier hardware fit plus the tier
// recommended for the detected hardware. It grounds the recommendation in real
// host resources (hostresources.Sample) and the real curated catalog
// (llm.ChatCatalog), never model guesswork — the same facts the local-model
// advisor tool uses.
package localruntimeview

import (
	"context"
	"fmt"
	"runtime"

	"roboticus/internal/core"
	"roboticus/internal/hostresources"
	"roboticus/internal/llm"
)

const gib = 1024 * 1024 * 1024

// SidecarStatus carries the live supervisor state of the bundled sidecars. It is
// injected by the daemon (the api layer cannot reach the supervisor directly);
// nil outside the daemon, in which case the snapshot omits live runtime state.
type SidecarStatus struct {
	Chat     string
	Embedder string
}

// ReadLocalRuntime assembles the Local runtime snapshot from config + the curated
// catalog + detected host resources. sidecar may be nil (live state omitted).
func ReadLocalRuntime(ctx context.Context, cfg *core.Config, sidecar *SidecarStatus) map[string]any {
	if cfg == nil {
		return map[string]any{"error": "config unavailable", "tiers": []any{}}
	}

	snap := hostresources.Sample(ctx)
	ram := snap.MemoryTotalBytes
	recommended := llm.SelectChatModel(ram)
	host := cfg.Models.LocalChatHost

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
			// "current" drives the row's "active" badge / suppresses its Enable button.
			// Gate it on host.Enable: a disabled host is not actively serving any tier,
			// so a disabled-but-pinned tier shows "Enable" (to re-activate), not "active".
			"current": m.ID == currentID && host.Enable,
		})
	}

	out := map[string]any{
		"embedding_engine": string(llm.EffectiveEmbeddingEngine(cfg)),
		"chat_host": map[string]any{
			"enabled":      host.Enable,
			"current_id":   currentID,
			"current_repo": host.GGUF.Repo,
			"current_file": host.GGUF.File,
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
		"recommended_id": recommended.ID,
		"tiers":          tiers,
	}
	if sidecar != nil {
		out["sidecar"] = map[string]any{"chat": sidecar.Chat, "embedder": sidecar.Embedder}
	}
	return out
}
