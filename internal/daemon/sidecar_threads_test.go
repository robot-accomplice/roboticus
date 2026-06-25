package daemon

import (
	"runtime"
	"testing"

	"roboticus/internal/core"
)

// sample /proc/cpuinfo for a 2-physical-core, 2-threads-per-core CPU: 4 logical
// processors, physical id 0, core ids 0,0,1,1 -> 2 physical cores.
const procCPUInfo2Core4Thread = `processor	: 0
physical id	: 0
core id		: 0
processor	: 1
physical id	: 0
core id		: 0
processor	: 2
physical id	: 0
core id		: 1
processor	: 3
physical id	: 0
core id		: 1
`

func TestParseLinuxPhysicalCores(t *testing.T) {
	if got := parseLinuxPhysicalCores(procCPUInfo2Core4Thread); got != 2 {
		t.Errorf("collapsing SMT siblings: got %d physical cores, want 2", got)
	}
	if got := parseLinuxPhysicalCores(""); got != 0 {
		t.Errorf("empty cpuinfo: got %d, want 0 (caller falls back)", got)
	}
	// No topology fields (some VMs/containers) -> 0 so the caller falls back.
	if got := parseLinuxPhysicalCores("processor\t: 0\nprocessor\t: 1\n"); got != 0 {
		t.Errorf("no physical/core id: got %d, want 0", got)
	}
}

func TestPhysicalCoreCountInvariant(t *testing.T) {
	got := physicalCoreCount()
	if got < 1 || got > runtime.NumCPU() {
		t.Errorf("physicalCoreCount()=%d must be in [1, NumCPU()=%d]", got, runtime.NumCPU())
	}
}

// resolveChatThreads must honor an explicit operator knob verbatim (clamped to
// logical), and auto-size to physical-cores-minus-reserve otherwise — never the
// old fixed 4 on a host with enough physical cores.
func TestResolveChatThreads(t *testing.T) {
	// Knob wins (2 is always <= logical on a test host).
	cfg := &core.Config{}
	cfg.Models.LocalChatHost.Threads = 2
	if got := resolveChatThreads(cfg); got != 2 {
		t.Errorf("explicit knob: got %d, want 2 (knob wins)", got)
	}
	// Knob above logical is clamped to logical.
	cfg.Models.LocalChatHost.Threads = 1 << 20
	if got := resolveChatThreads(cfg); got != runtime.NumCPU() {
		t.Errorf("oversized knob: got %d, want clamp to logical %d", got, runtime.NumCPU())
	}
	// Auto (knob unset) == max(floor, physical-reserve), clamped to logical.
	phys := physicalCoreCount()
	want := phys - chatThreadReserve
	if want < chatThreadsFloor {
		want = chatThreadsFloor
	}
	if want > runtime.NumCPU() {
		want = runtime.NumCPU()
	}
	if got := resolveChatThreads(&core.Config{}); got != want {
		t.Errorf("auto: got %d, want %d", got, want)
	}
	// The regression: a host with enough physical cores must scale past the old fixed 4.
	if phys >= 7 {
		if got := resolveChatThreads(&core.Config{}); got <= 4 {
			t.Errorf("on a %d-physical host auto threads must exceed the old fixed 4, got %d", phys, got)
		}
	}
}

func TestResolveEmbedderThreadsBounded(t *testing.T) {
	got := resolveEmbedderThreads()
	hi := embedderThreadCap
	if l := runtime.NumCPU(); l < hi {
		hi = l
	}
	if got < embedderThreadsFloor || got > hi {
		t.Errorf("resolveEmbedderThreads()=%d must be in [%d, %d]", got, embedderThreadsFloor, hi)
	}
}
