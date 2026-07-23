package voice

import (
	"testing"

	"roboticus/internal/core"
)

// TestWhisperSidecarSpecConfigured_MatchesVoiceIsConfigured pins core's mirrored
// condition (core.WhisperSidecarSpecConfigured) to this package's WhisperSpec.IsConfigured.
// core cannot import internal/voice (voice imports core), so the whisper-sidecar
// coherence validator in core carries its own copy of the condition rather than calling
// this method directly. This is the drift guard for that copy - the same shape as
// TestSidecarChatProviderName_MatchesCoreRoutePrefix (internal/llm) uses for the
// bundled-chat route prefix - and it fails loudly if either condition is edited without
// the other.
func TestWhisperSidecarSpecConfigured_MatchesVoiceIsConfigured(t *testing.T) {
	revision := "0123456789abcdef0123456789abcdef01234567"
	specs := []WhisperSpec{
		{},
		{Repo: "ggerganov/whisper.cpp", Revision: revision, File: "ggml-base.en.bin", SHA256: "deadbeef", ModelName: "whisper-base.en"},
		{Repo: "ggerganov/whisper.cpp", URL: "https://example.com/ggml-base.en.bin", File: "ggml-base.en.bin", SHA256: "deadbeef", ModelName: "whisper-base.en"},
		{Revision: revision, File: "ggml-base.en.bin", SHA256: "deadbeef", ModelName: "whisper-base.en"},
		{Repo: "ggerganov/whisper.cpp", Revision: revision, SHA256: "deadbeef", ModelName: "whisper-base.en"},
		{Repo: "ggerganov/whisper.cpp", Revision: revision, File: "ggml-base.en.bin", ModelName: "whisper-base.en"},
		{Repo: "ggerganov/whisper.cpp", File: "ggml-base.en.bin", SHA256: "deadbeef", ModelName: "whisper-base.en"},
		{Repo: "ggerganov/whisper.cpp", Revision: revision, File: "ggml-base.en.bin", SHA256: "deadbeef"},
	}
	for _, spec := range specs {
		want := spec.IsConfigured()
		got := core.WhisperSidecarSpecConfigured(spec.Repo, spec.Revision, spec.File, spec.SHA256, spec.URL, spec.ModelName)
		if got != want {
			t.Errorf("core.WhisperSidecarSpecConfigured drifted from WhisperSpec.IsConfigured for spec %+v: core=%v voice=%v", spec, got, want)
		}
	}
}
