package pipeline

import (
	"roboticus/internal/pipeline/guards"
	"testing"
)

func TestGuardRegistry_Chain(t *testing.T) {
	tests := []struct {
		name      string
		preset    guards.GuardSetPreset
		wantCount int
	}{
		{"full set", guards.GuardSetFull, 4},
		{"stream set", guards.GuardSetStream, 4},
		{"none set", guards.GuardSetNone, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reg := guards.NewDefaultGuardRegistry()
			chain := reg.Chain(tt.preset)
			if chain.Len() != tt.wantCount {
				t.Errorf("Chain(%v).Len() = %d, want %d", tt.preset, chain.Len(), tt.wantCount)
			}
		})
	}
}

func TestGuardRegistry_Get(t *testing.T) {
	reg := guards.NewDefaultGuardRegistry()

	g, ok := reg.Get("system_prompt_leak")
	if !ok {
		t.Fatal("expected to find system_prompt_leak guard")
	}
	if g.Name() != "system_prompt_leak" {
		t.Errorf("Name() = %q, want %q", g.Name(), "system_prompt_leak")
	}

	_, ok = reg.Get("nonexistent")
	if ok {
		t.Error("expected nonexistent guard to not be found")
	}
}

func TestGuardRegistry_Register(t *testing.T) {
	reg := guards.NewGuardRegistry()
	reg.Register(guards.NewSystemPromptLeakGuard())

	if _, ok := reg.Get("system_prompt_leak"); !ok {
		t.Error("registered guard not found")
	}
}

func TestPipeline_GuardsForPreset_UsesRegistryWhenNoCustomGuards(t *testing.T) {
	pipe := New(PipelineDeps{})

	full := pipe.guardsForPreset(guards.GuardSetFull)
	stream := pipe.guardsForPreset(guards.GuardSetStream)

	if full == nil || stream == nil {
		t.Fatal("expected preset guard chains to resolve from registry")
	}
	if full.Len() != guards.NewDefaultGuardRegistry().Chain(guards.GuardSetFull).Len() {
		t.Fatalf("full preset len = %d, want registry len %d", full.Len(), guards.NewDefaultGuardRegistry().Chain(guards.GuardSetFull).Len())
	}
	if stream.Len() != guards.NewDefaultGuardRegistry().Chain(guards.GuardSetStream).Len() {
		t.Fatalf("stream preset len = %d, want registry len %d", stream.Len(), guards.NewDefaultGuardRegistry().Chain(guards.GuardSetStream).Len())
	}
	if none := pipe.guardsForPreset(guards.GuardSetNone); none != nil {
		t.Fatal("GuardSetNone should resolve to nil guard chain")
	}
}

func TestPipeline_GuardsForPreset_PreservesCustomGuardChains(t *testing.T) {
	custom := guards.NewGuardChain(guards.NewSystemPromptLeakGuard())
	pipe := New(PipelineDeps{Guards: custom})

	if got := pipe.guardsForPreset(guards.GuardSetFull); got != custom {
		t.Fatal("custom guard chain should be preserved for explicit pipeline deps")
	}
	if got := pipe.guardsForPreset(guards.GuardSetStream); got != custom {
		t.Fatal("custom guard chain should be preserved across presets for explicit pipeline deps")
	}
	if got := pipe.guardsForPreset(guards.GuardSetNone); got != nil {
		t.Fatal("GuardSetNone should still disable custom guard chain")
	}
}
