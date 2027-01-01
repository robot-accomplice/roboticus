package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/hostresources"
	hostsampler "roboticus/internal/hostresources/sampler"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// TestLocalModelNudgeGuidance_PureDecision pins exactly when the nudge fires: only
// when the host is enabled, still on the floor, and the hardware supports a strictly
// better model. Everything else is silent.
func TestLocalModelNudgeGuidance_PureDecision(t *testing.T) {
	floorID := llm.FloorChatModel().ID

	t.Run("on floor + ample RAM -> nudges to a better model", func(t *testing.T) {
		g := localModelNudgeGuidance(true, true, 16*llm.GiB)
		if g == "" {
			t.Fatal("expected a nudge")
		}
		// The nudge is contention-aware (SHARED default), so it names the right-sized
		// pick (phi-3.5-mini on a 16GB SHARED box — the 7B would swap under a live app
		// pile), not SelectChatModel's total-RAM pick.
		want := llm.SelectChatModelContended(16*llm.GiB, llm.HostProfileShared).ID
		if want == floorID {
			t.Fatal("test premise wrong: 16GB should select a non-floor model")
		}
		if !strings.Contains(g, want) {
			t.Errorf("nudge should name the recommended id %q: %s", want, g)
		}
		if !strings.Contains(g, "set_local_model") {
			t.Errorf("nudge should point at the set_local_model tool: %s", g)
		}
	})

	t.Run("host disabled -> silent", func(t *testing.T) {
		if g := localModelNudgeGuidance(false, false, 64*llm.GiB); g != "" {
			t.Errorf("disabled host must not nudge, got %q", g)
		}
	})

	t.Run("not on floor (already upgraded) -> silent", func(t *testing.T) {
		if g := localModelNudgeGuidance(true, false, 64*llm.GiB); g != "" {
			t.Errorf("already-upgraded host must not nudge, got %q", g)
		}
	})

	t.Run("on floor but low/undetected RAM (floor is best) -> silent", func(t *testing.T) {
		if g := localModelNudgeGuidance(true, true, 2*llm.GiB); g != "" {
			t.Errorf("no better model fits -> no nudge, got %q", g)
		}
		if g := localModelNudgeGuidance(true, true, 0); g != "" {
			t.Errorf("undetected RAM -> no nudge, got %q", g)
		}
	})
}

// TestLocalModelOnboardingGuidance_FiresOnce proves the end-to-end gate: with the
// host on the floor and ample RAM, the first call emits the nudge and records the
// flag; the second call is silent (no nagging).
func TestLocalModelOnboardingGuidance_FiresOnce(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	// Put the install on the floor model (what setup does).
	floor := llm.FloorChatModel().GGUF
	if _, err := core.SetLocalChatHostModel(context.Background(), store, core.GGUFSpecConfig{
		Repo: floor.Repo, Revision: floor.Revision, File: floor.File, SHA256: floor.SHA256, Size: floor.Size,
	}, "bundled-llama.cpp"); err != nil {
		t.Fatal(err)
	}
	restore := hostsampler.SetSamplerForTests(func(context.Context) hostresources.Snapshot {
		return hostresources.Snapshot{MemoryTotalBytes: 32 * llm.GiB}
	})
	defer restore()

	first := localModelOnboardingGuidance(context.Background(), store)
	if first == "" {
		t.Fatal("first call should emit the onboarding nudge")
	}
	second := localModelOnboardingGuidance(context.Background(), store)
	if second != "" {
		t.Errorf("nudge must fire once; second call should be silent, got %q", second)
	}
}

// TestLocalModelOnboardingGuidance_SilentWhenNotOnFloor confirms an already-upgraded
// install never nudges (and never even needs the flag).
func TestLocalModelOnboardingGuidance_SilentWhenNotOnFloor(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	upgraded, ok := llm.ChatModelByID("qwen2.5-7b")
	if !ok {
		t.Fatal("catalog must contain qwen2.5-7b")
	}
	if _, err := core.SetLocalChatHostModel(context.Background(), store, core.GGUFSpecConfig{
		Repo:     upgraded.GGUF.Repo,
		Revision: upgraded.GGUF.Revision,
		File:     upgraded.GGUF.File,
		SHA256:   upgraded.GGUF.SHA256,
		Size:     upgraded.GGUF.Size,
	}, "bundled-llama.cpp"); err != nil {
		t.Fatal(err)
	}
	restore := hostsampler.SetSamplerForTests(func(context.Context) hostresources.Snapshot {
		return hostresources.Snapshot{MemoryTotalBytes: 64 * llm.GiB}
	})
	defer restore()

	if g := localModelOnboardingGuidance(context.Background(), store); g != "" {
		t.Errorf("upgraded install must not nudge, got %q", g)
	}
}
