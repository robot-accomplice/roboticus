package guards

import "testing"

// The pipeline used to carry this choice as three fields. These cases pin the
// rules that the fold must keep: GuardSetNone always disables guards, an
// injected chain (the test and connector seam) beats the registry, and the
// registry supplies the hard-safety chain when nothing is injected.
func TestSource_For(t *testing.T) {
	override := NewGuardChain(&SystemPromptLeakGuard{})

	if got := NewSource(override).For(GuardSetNone); got != nil {
		t.Errorf("GuardSetNone with an override returned %v, want nil: a no-guard turn must stay unguarded", got)
	}
	if got := NewSource(override).For(GuardSetFull); got != override {
		t.Errorf("override not used for GuardSetFull: an injected chain must replace the registry")
	}

	for _, preset := range []GuardSetPreset{GuardSetFull, GuardSetStream} {
		got := NewSource(nil).For(preset)
		if got == nil || got.Len() != 6 {
			t.Fatalf("registry chain for %v = %v, want the 6 hard-safety/truthfulness guards", preset, got)
		}
	}

	if got := (Source{}).For(GuardSetFull); got != nil {
		t.Errorf("zero Source returned %v, want nil", got)
	}
}
