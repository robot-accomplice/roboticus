package daemon

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// Sidecar CPU-thread sizing. A fixed thread count (the old chatThreads=4) pinned a
// large model to a handful of cores on a many-core host, so the model could not
// finish a turn before the inference deadline and the bundled-chat breaker opened.
// llama.cpp CPU inference scales with PHYSICAL cores — SMT/hyperthread siblings buy
// ~nothing and oversubscription hurts — so we derive physical cores and leave
// headroom for the daemon + OS. An operator knob overrides the auto value.
const (
	// chatThreadsFloor is the minimum chat generation thread count: small hosts
	// keep the old default, large hosts scale up.
	chatThreadsFloor = 4
	// chatThreadReserve is the number of physical cores left for the daemon + OS
	// when auto-sizing the latency-critical chat host.
	chatThreadReserve = 2

	// The embedder is light (short inputs + a background backfill sweep), so it
	// reserves the same headroom but caps lower than the chat host.
	embedderThreadsFloor  = 4
	embedderThreadReserve = 2
	embedderThreadCap     = 8
)

// resolveChatThreads returns the chat sidecar's --threads value. An explicit
// operator knob (models.local_chat_host.threads > 0) wins, clamped to
// [1, logical cores]; a knob above the physical-core count is honored but warned
// (SMT oversubscription buys ~nothing). Otherwise it auto-sizes to
// physical-cores-minus-reserve, floored at chatThreadsFloor.
func resolveChatThreads(cfg *core.Config) int {
	logical := runtime.NumCPU()
	if cfg != nil {
		if knob := cfg.Models.LocalChatHost.Threads; knob > 0 {
			if knob > logical {
				knob = logical
			}
			if phys := physicalCoreCount(); knob > phys {
				log.Warn().Int("threads", knob).Int("physical_cores", phys).
					Msg("models.local_chat_host.threads exceeds physical cores; SMT oversubscription buys little for llama.cpp CPU inference")
			}
			return knob
		}
	}
	t := physicalCoreCount() - chatThreadReserve
	if t < chatThreadsFloor {
		t = chatThreadsFloor
	}
	if t > logical {
		t = logical
	}
	return t
}

// resolveEmbedderThreads auto-sizes the embedder sidecar's --threads. The embedder
// is light, so it caps lower than the chat host; no knob (the load never warrants
// per-host tuning).
func resolveEmbedderThreads() int {
	t := physicalCoreCount() - embedderThreadReserve
	if t > embedderThreadCap {
		t = embedderThreadCap
	}
	if t < embedderThreadsFloor {
		t = embedderThreadsFloor
	}
	if l := runtime.NumCPU(); t > l {
		t = l
	}
	return t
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
// not a hot path). Returns 0 on any error so the caller falls back to logical.
func darwinPhysicalCores() int {
	out, err := exec.Command("sysctl", "-n", "hw.physicalcpu").Output()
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
