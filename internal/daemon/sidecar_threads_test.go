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

// The two core shares partition the whole machine — the design rationale (chat
// gets the majority, the embedder the rest), not three opaque magic numbers.
func TestCoreSharesPartitionTheBox(t *testing.T) {
	if chatCoreSharePercent+embedderCoreSharePercent != wholePercent {
		t.Errorf("chat (%d%%) + embedder (%d%%) shares must partition the box (sum to %d%%), got %d%%",
			chatCoreSharePercent, embedderCoreSharePercent, wholePercent, chatCoreSharePercent+embedderCoreSharePercent)
	}
}

// coresForShare returns share% of physical cores, floored at the minimum and
// capped by the usable (cgroup-aware) budget.
func TestCoresForShare(t *testing.T) {
	phys := physicalCoreCount()
	for _, pct := range []int{chatCoreSharePercent, embedderCoreSharePercent} {
		want := phys * pct / wholePercent
		if want < minSidecarThreads {
			want = minSidecarThreads
		}
		if want > usableCPUs() {
			want = usableCPUs()
		}
		if got := coresForShare(pct); got != want {
			t.Errorf("coresForShare(%d): got %d, want %d (%d%% of %d physical)", pct, got, want, pct, phys)
		}
		if got := coresForShare(pct); got < minSidecarThreads {
			t.Errorf("coresForShare(%d)=%d below minimum %d", pct, got, minSidecarThreads)
		}
	}
}

// resolveChatThreads must honor an explicit operator knob verbatim (clamped to the
// usable budget), and otherwise take chatCoreSharePercent of physical cores — never
// the old fixed 4 on a host with enough cores.
func TestResolveChatThreads(t *testing.T) {
	// Knob wins (2 is always <= budget on a test host).
	cfg := &core.Config{}
	cfg.Models.LocalChatHost.Threads = 2
	if got := resolveChatThreads(cfg); got != 2 {
		t.Errorf("explicit knob: got %d, want 2 (knob wins)", got)
	}
	// Knob above the usable CPU budget is clamped to it (cgroup-aware ceiling).
	cfg.Models.LocalChatHost.Threads = 1 << 20
	if got := resolveChatThreads(cfg); got != usableCPUs() {
		t.Errorf("oversized knob: got %d, want clamp to usable budget %d", got, usableCPUs())
	}
	// Auto (knob unset) == the chat core share.
	phys := physicalCoreCount()
	if got, want := resolveChatThreads(&core.Config{}), coresForShare(chatCoreSharePercent); got != want {
		t.Errorf("auto: got %d, want %d (%d%% of %d physical)", got, want, chatCoreSharePercent, phys)
	}
	// Never exceed the usable CPU budget — the container-oversubscription guard.
	if got := resolveChatThreads(&core.Config{}); got > usableCPUs() {
		t.Errorf("auto threads %d exceed usable CPU budget %d (would oversubscribe a CPU-limited host)", got, usableCPUs())
	}
	// The regression: a host with enough physical cores AND budget must scale past the old fixed 4.
	if phys >= 7 && usableCPUs() >= 7 {
		if got := resolveChatThreads(&core.Config{}); got <= 4 {
			t.Errorf("on a %d-physical host auto threads must exceed the old fixed 4, got %d", phys, got)
		}
	}
}

func TestUsableCPUsInvariant(t *testing.T) {
	if got := usableCPUs(); got < 1 || got > runtime.NumCPU() {
		t.Errorf("usableCPUs()=%d must be in [1, NumCPU()=%d]", got, runtime.NumCPU())
	}
}

func TestResolveEmbedderThreads(t *testing.T) {
	if got, want := resolveEmbedderThreads(), coresForShare(embedderCoreSharePercent); got != want {
		t.Errorf("embedder: got %d, want %d (%d%% of physical)", got, want, embedderCoreSharePercent)
	}
	if got := resolveEmbedderThreads(); got < minSidecarThreads || got > usableCPUs() {
		t.Errorf("resolveEmbedderThreads()=%d must be in [%d, %d]", got, minSidecarThreads, usableCPUs())
	}
}

// TestResolveChatTuning pins the no-hardcoding contract for the chat sidecar
// invocation: an empty config falls back to the built-in defaults (behavior-
// preserving), and explicit operator knobs are honored verbatim.
func TestResolveChatTuning(t *testing.T) {
	// AUTO (empty config) -> built-in defaults; GpuLayers stays 0 so the flag is omitted.
	def := resolveChatTuning(&core.Config{})
	if def.CtxSize != chatCtxSize || def.BatchSize != chatBatchSize || def.UbatchSize != chatUbatchSize {
		t.Errorf("AUTO tuning must fall back to built-in defaults; got %+v", def)
	}
	if def.GpuLayers != 0 {
		t.Errorf("AUTO GpuLayers must be 0 (omit --n-gpu-layers); got %d", def.GpuLayers)
	}
	// Explicit knobs are honored verbatim.
	cfg := &core.Config{}
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{CtxSize: 4096, BatchSize: 128, UbatchSize: 64, GpuLayers: 15}
	got := resolveChatTuning(cfg)
	if got.CtxSize != 4096 || got.BatchSize != 128 || got.UbatchSize != 64 || got.GpuLayers != 15 {
		t.Errorf("explicit knobs must be honored; got %+v", got)
	}
}
