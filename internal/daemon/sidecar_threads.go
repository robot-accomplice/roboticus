package daemon

import (
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/hardware"
)

// Sidecar CPU-thread sizing. A fixed thread count (the old chatThreads=4) pinned a
// large model to a handful of cores on a many-core host, so the model could not
// finish a turn before the inference deadline and the bundled-chat breaker opened.
// llama.cpp CPU inference scales with PHYSICAL cores — SMT/hyperthread siblings buy
// ~nothing and oversubscription hurts. Rather than opaque fixed thread counts, each
// sidecar gets a SHARE of the host's physical cores (detected by internal/hardware):
// one number per sidecar with a clear meaning ("what fraction of the machine this
// sidecar may use"), scaled to the host and overridable per host. The two shares
// partition the box by workload weight.
const (
	// chatCoreSharePercent is the share of the host's physical cores the chat
	// sidecar uses by default. The chat host is the latency-critical hot path, so
	// it takes the large majority of the box. Override per host with an explicit
	// models.local_chat_host.threads count.
	chatCoreSharePercent = 75
	// embedderCoreSharePercent is the embedder's default share — the rest of the
	// box. The embedder is light (short inputs + a background backfill sweep), so a
	// quarter is ample; together the two shares sum to the whole machine.
	embedderCoreSharePercent = 25
	// wholePercent is the denominator that turns a core-share percent into a count.
	wholePercent = 100
	// minSidecarThreads is the hard minimum: a sidecar must run at least one thread.
	minSidecarThreads = 1
)

// coresForShare returns sharePercent of the host's physical cores — at least
// minSidecarThreads, and never above the usable CPU budget (cgroup-aware). This is
// the single hardware-informed sizing primitive both sidecars use.
func coresForShare(sharePercent int) int {
	t := hardware.PhysicalCores() * sharePercent / wholePercent
	if t < minSidecarThreads {
		t = minSidecarThreads
	}
	if b := hardware.UsableCPUs(); t > b {
		t = b
	}
	return t
}

// resolveChatThreads returns the chat sidecar's --threads value. An explicit
// operator knob (models.local_chat_host.threads > 0) wins, clamped to the usable
// CPU budget; a knob above the physical-core count is honored but warned (SMT
// oversubscription buys ~nothing). Otherwise the chat host takes
// chatCoreSharePercent of the host's physical cores.
func resolveChatThreads(cfg *core.Config) int {
	if cfg != nil {
		if knob := cfg.Models.LocalChatHost.Threads; knob > 0 {
			if b := hardware.UsableCPUs(); knob > b {
				knob = b
			}
			if phys := hardware.PhysicalCores(); knob > phys {
				log.Warn().Int("threads", knob).Int("physical_cores", phys).
					Msg("models.local_chat_host.threads exceeds physical cores; SMT oversubscription buys little for llama.cpp CPU inference")
			}
			return knob
		}
	}
	return coresForShare(chatCoreSharePercent)
}

// resolveEmbedderThreads sizes the embedder sidecar's --threads to
// embedderCoreSharePercent of the host's physical cores. The embedder is light, so
// its share is small; no operator knob (the load never warrants per-host tuning).
func resolveEmbedderThreads() int {
	return coresForShare(embedderCoreSharePercent)
}
