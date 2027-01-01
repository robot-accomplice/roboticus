package daemon

import (
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/hardware"
)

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
	phys := hardware.PhysicalCores()
	for _, pct := range []int{chatCoreSharePercent, embedderCoreSharePercent} {
		want := phys * pct / wholePercent
		if want < minSidecarThreads {
			want = minSidecarThreads
		}
		if want > hardware.UsableCPUs() {
			want = hardware.UsableCPUs()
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
	if got := resolveChatThreads(cfg); got != hardware.UsableCPUs() {
		t.Errorf("oversized knob: got %d, want clamp to usable budget %d", got, hardware.UsableCPUs())
	}
	// Auto (knob unset) == the chat core share.
	phys := hardware.PhysicalCores()
	if got, want := resolveChatThreads(&core.Config{}), coresForShare(chatCoreSharePercent); got != want {
		t.Errorf("auto: got %d, want %d (%d%% of %d physical)", got, want, chatCoreSharePercent, phys)
	}
	// Never exceed the usable CPU budget — the container-oversubscription guard.
	if got := resolveChatThreads(&core.Config{}); got > hardware.UsableCPUs() {
		t.Errorf("auto threads %d exceed usable CPU budget %d (would oversubscribe a CPU-limited host)", got, hardware.UsableCPUs())
	}
	// The regression: a host with enough physical cores AND budget must scale past the old fixed 4.
	if phys >= 7 && hardware.UsableCPUs() >= 7 {
		if got := resolveChatThreads(&core.Config{}); got <= 4 {
			t.Errorf("on a %d-physical host auto threads must exceed the old fixed 4, got %d", phys, got)
		}
	}
}

func TestResolveEmbedderThreads(t *testing.T) {
	if got, want := resolveEmbedderThreads(), coresForShare(embedderCoreSharePercent); got != want {
		t.Errorf("embedder: got %d, want %d (%d%% of physical)", got, want, embedderCoreSharePercent)
	}
	if got := resolveEmbedderThreads(); got < minSidecarThreads || got > hardware.UsableCPUs() {
		t.Errorf("resolveEmbedderThreads()=%d must be in [%d, %d]", got, minSidecarThreads, hardware.UsableCPUs())
	}
}

// TestResolveChatTuning pins the no-hardcoding contract for the chat sidecar
// invocation: an empty config falls back to the built-in defaults (behavior-
// preserving), and explicit operator knobs are honored verbatim.
func TestResolveChatTuning(t *testing.T) {
	// AUTO (empty config): batch/ubatch fall back to the built-in defaults and GpuLayers
	// stays 0 (flag omitted). CtxSize is host-adaptive (RAM-derived), NOT a fixed default, so
	// it is pinned via an injected host snapshot rather than the live hardware.Detect path,
	// which is environment-dependent: a RAM-tight CI runner derives a window below the ceiling
	// (the prior `!= chatCtxSize` assertion failed on a ~14 GiB Linux runner, deriving 14336).
	// On an ample-RAM host the derivation saturates at the ceiling.
	def := resolveChatTuningFor(&core.Config{}, hardware.Assessment{TotalRAMBytes: 64 * gib})
	if def.CtxSize != chatCtxCeiling || def.BatchSize != chatBatchSize || def.UbatchSize != chatUbatchSize {
		t.Errorf("AUTO tuning must derive the ctx ceiling on an ample-RAM host and default batch/ubatch; got %+v", def)
	}
	// AUTO GpuLayers is now hardware-derived (resolveGpuLayers): 0 on a CPU-only host so
	// the flag is omitted, full offload where a GPU backend serves. Pin the CPU case
	// deterministically via an injected assessment (the full backend matrix is covered
	// by TestResolveGpuLayers).
	if cpu := resolveChatTuningFor(&core.Config{}, hardware.Assessment{GPU: hardware.GPUBackendCPU}); cpu.GpuLayers != 0 {
		t.Errorf("AUTO GpuLayers on a CPU host must be 0 (omit --n-gpu-layers); got %d", cpu.GpuLayers)
	}
	// Explicit knobs are honored verbatim.
	cfg := &core.Config{}
	cfg.Models.LocalChatHost = core.LocalChatHostConfig{CtxSize: 4096, BatchSize: 128, UbatchSize: 64, GpuLayers: 15}
	got := resolveChatTuning(cfg)
	if got.CtxSize != 4096 || got.BatchSize != 128 || got.UbatchSize != 64 || got.GpuLayers != 15 {
		t.Errorf("explicit knobs must be honored; got %+v", got)
	}
}

// TestResolveChatThreadsFor_PerModelSizingAndMechanicParity verifies KOP-47 / KOP-68:
// small models cap threads to avoid sync overhead, medium models cap at 12, large
// models take the full 75% physical-core share, explicit knobs win, and the mechanic's
// DescribeChatHostTuning agrees with resolveChatTuningFor (one fact, one owner).
func TestResolveChatThreadsFor_PerModelSizingAndMechanicParity(t *testing.T) {
	bigHost := hardware.Assessment{
		TotalRAMBytes: 64 * gib,
		PhysicalCores: 32,
		UsableCores:   64,
		GPU:           hardware.GPUBackendCPU,
	}

	if got := resolveChatThreadsFor(&core.Config{}, bigHost, 1<<30); got != smallModelMaxThreads {
		t.Errorf("small (1 GiB) model on 32-core host: got %d threads, want %d", got, smallModelMaxThreads)
	}
	if got := resolveChatThreadsFor(&core.Config{}, bigHost, 4<<30); got != mediumModelMaxThreads {
		t.Errorf("medium (4 GiB) model on 32-core host: got %d threads, want %d", got, mediumModelMaxThreads)
	}
	if got := resolveChatThreadsFor(&core.Config{}, bigHost, 18<<30); got != 24 {
		t.Errorf("large (18 GiB) model on 32-core host: got %d threads, want 24 (75%% of 32)", got)
	}

	// Explicit override wins even on a small model.
	overrideCfg := &core.Config{}
	overrideCfg.Models.LocalChatHost.Threads = 10
	if got := resolveChatThreadsFor(overrideCfg, bigHost, 1<<30); got != 10 {
		t.Errorf("explicit threads override: got %d, want 10", got)
	}

	// Mechanic's DescribeChatHostTuning must agree with daemon's resolveChatTuningFor.
	launched := resolveChatTuningFor(overrideCfg, bigHost)
	described := DescribeChatHostTuning(overrideCfg, bigHost)
	if described.Threads != launched.Threads || !described.ThreadsOverride {
		t.Errorf("mechanic/daemon thread mismatch: described=%+v launched=%+v", described, launched)
	}
	if described.EmbedderThreads != 8 {
		t.Errorf("embedder threads on 32-core host: got %d, want 8 (25%% of 32)", described.EmbedderThreads)
	}
}
