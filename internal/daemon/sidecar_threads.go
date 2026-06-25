package daemon

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// Sidecar CPU-thread sizing. A fixed thread count (the old chatThreads=4) pinned a
// large model to a handful of cores on a many-core host, so the model could not
// finish a turn before the inference deadline and the bundled-chat breaker opened.
// llama.cpp CPU inference scales with PHYSICAL cores — SMT/hyperthread siblings buy
// ~nothing and oversubscription hurts. Rather than opaque fixed thread counts, each
// sidecar gets a SHARE of the host's physical cores: one number per sidecar with a
// clear meaning ("what fraction of the machine this sidecar may use"), scaled to the
// host and overridable per host. The two shares partition the box by workload weight.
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

	// sidecarSysctlTimeout bounds the darwin physical-core probe so a wedged
	// sysctl can never block a sidecar launch (the boot path) or hold the chat
	// restart mutex (the model-swap path) indefinitely; on timeout it falls back
	// to the logical-core count.
	sidecarSysctlTimeout = 2 * time.Second
)

// usableCPUs is the CPU budget the daemon may actually use: the lower of the
// logical CPU count and GOMAXPROCS, which on Go 1.25+ is derived from the cgroup
// CPU quota. It keeps thread sizing honest inside a CPU-limited container, where
// /proc/cpuinfo and runtime.NumCPU() still report the WHOLE host — without it a
// 2-CPU pod on a 64-core node would size 62 threads onto 2 cores and oversubscribe
// far worse than the old fixed 4.
func usableCPUs() int {
	n := runtime.NumCPU()
	if g := runtime.GOMAXPROCS(0); g > 0 && g < n {
		n = g
	}
	return n
}

// coresForShare returns sharePercent of the host's physical cores — at least
// minSidecarThreads, and never above the usable CPU budget (cgroup-aware). This is
// the single hardware-informed sizing primitive both sidecars use.
func coresForShare(sharePercent int) int {
	t := physicalCoreCount() * sharePercent / wholePercent
	if t < minSidecarThreads {
		t = minSidecarThreads
	}
	if b := usableCPUs(); t > b {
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
			if b := usableCPUs(); knob > b {
				knob = b
			}
			if phys := physicalCoreCount(); knob > phys {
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

// physicalCoreCount returns the host's physical CPU core count, falling back to
// runtime.NumCPU() (logical) when the platform can't be probed. Always in
// [1, NumCPU()].
func physicalCoreCount() int {
	logical := runtime.NumCPU()
	var phys int
	switch runtime.GOOS {
	case "darwin":
		phys = darwinPhysicalCores()
	case "linux":
		phys = parseLinuxPhysicalCores(readProcCPUInfo())
	}
	if phys < 1 || phys > logical {
		return logical
	}
	return phys
}

// darwinPhysicalCores reads hw.physicalcpu via sysctl (run once per sidecar launch,
// not a hot path). Bounded by sidecarSysctlTimeout so a wedged sysctl can never
// block the launch/restart path; returns 0 on any error (incl. timeout) so the
// caller falls back to the logical-core count.
func darwinPhysicalCores() int {
	ctx, cancel := context.WithTimeout(context.Background(), sidecarSysctlTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "sysctl", "-n", "hw.physicalcpu").Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

func readProcCPUInfo() string {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	return string(b)
}

// parseLinuxPhysicalCores counts unique (physical id, core id) pairs in
// /proc/cpuinfo content — the physical core count, collapsing SMT siblings (which
// share a core id). Returns 0 when the topology fields are absent (some VMs /
// containers), so the caller falls back to logical.
func parseLinuxPhysicalCores(cpuinfo string) int {
	if cpuinfo == "" {
		return 0
	}
	seen := map[string]struct{}{}
	var pid, cid string
	var haveP, haveC bool
	flush := func() {
		if haveP && haveC {
			seen[pid+":"+cid] = struct{}{}
		}
		pid, cid, haveP, haveC = "", "", false, false
	}
	for _, line := range strings.Split(cpuinfo, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "processor":
			// Start of a new logical-CPU block — flush the previous one. Handles
			// cpuinfo with no blank line between blocks (blank lines also flush).
			flush()
		case "physical id":
			pid, haveP = strings.TrimSpace(val), true
		case "core id":
			cid, haveC = strings.TrimSpace(val), true
		}
	}
	flush()
	return len(seen)
}
