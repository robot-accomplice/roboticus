// Package hardware centralizes host hardware detection (CPU, RAM, GPU) so install,
// the mechanic maintenance plane, and the daemon all ask "what can this machine
// run?" through one path and get the same answer, instead of each re-deriving it.
package hardware

import (
	"context"
	"os"
	"os/exec"

	"roboticus/internal/core"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// sysctlTimeout bounds the darwin physical-core probe so a wedged sysctl can never
// block a caller (a sidecar launch, install, or the mechanic); on timeout the probe
// falls back to the logical-core count.
const sysctlTimeout = 2 * time.Second

// UsableCPUs is the CPU budget the process may actually use: the lower of the logical
// CPU count and GOMAXPROCS, which on Go 1.25+ is derived from the cgroup CPU quota. It
// keeps sizing honest inside a CPU-limited container, where /proc/cpuinfo and
// runtime.NumCPU() still report the WHOLE host, so without it a 2-CPU pod on a 64-core
// node would size threads onto the whole node and oversubscribe its 2 cores.
func UsableCPUs() int {
	n := runtime.NumCPU()
	if g := runtime.GOMAXPROCS(0); g > 0 && g < n {
		n = g
	}
	return n
}

// PhysicalCores returns the host's physical CPU core count, falling back to
// runtime.NumCPU() (logical) when the platform can't be probed. Always in
// [1, NumCPU()]. llama.cpp CPU inference scales with PHYSICAL cores: SMT/hyperthread
// siblings buy ~nothing and oversubscription hurts, so this is the honest sizing and
// assessment input, not the logical count.
func PhysicalCores() int {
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

// darwinPhysicalCores reads hw.physicalcpu via sysctl, bounded by sysctlTimeout so a
// wedged sysctl can never block the caller; returns 0 on any error (incl. timeout) so
// PhysicalCores falls back to the logical-core count.
func darwinPhysicalCores() int {
	ctx, cancel := context.WithTimeout(context.Background(), sysctlTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, core.ResolveSystemBinary("sysctl"), "-n", "hw.physicalcpu").Output()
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

// parseLinuxPhysicalCores counts unique (physical id, core id) pairs in /proc/cpuinfo
// content: the physical core count, collapsing SMT siblings (which share a core id).
// Returns 0 when the topology fields are absent (some VMs/containers) so PhysicalCores
// falls back to logical.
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
			// Start of a new logical-CPU block, then flush the previous one. Handles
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
