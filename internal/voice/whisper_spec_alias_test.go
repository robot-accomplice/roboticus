package voice

import (
	"testing"

	"roboticus/internal/core"
)

// TestWhisperSpec_IsAliasOfCoreSpec pins the one property the alias exists for: sidecar
// code in this package can name voice.WhisperSpec, build one, and call IsConfigured on
// it, while the value remains assignable to and from core.WhisperSpec without a
// conversion. If someone turns the alias into a defined type (`type WhisperSpec
// core.WhisperSpec`), the cross-assignments below stop compiling - which is the point,
// because a defined type would reintroduce the duplicate predicate this replaced.
func TestWhisperSpec_IsAliasOfCoreSpec(t *testing.T) {
	spec := WhisperSpec{
		Repo:      "ggerganov/whisper.cpp",
		Revision:  "0123456789abcdef0123456789abcdef01234567",
		File:      "ggml-base.en.bin",
		SHA256:    "deadbeef",
		ModelName: "whisper-base.en",
	}
	// Taking a core.WhisperSpec and returning it as a WhisperSpec, then calling it with a
	// WhisperSpec, only compiles while the two names denote one type.
	roundTrip := func(s core.WhisperSpec) WhisperSpec { return s }
	back := roundTrip(spec)

	if !back.IsConfigured() {
		t.Fatalf("a fully pinned spec must report configured through the alias, got false for %+v", back)
	}
	if (WhisperSpec{}).IsConfigured() {
		t.Fatal("a zero spec must report unconfigured through the alias")
	}
}
