package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/voice"
)

// TestShouldWarnMacOSSpeechPermission encodes WHY the pre-authorization notice fires: exactly once,
// only when the mac Speech helper is the selected transcriber and the recognizer has not been asked
// yet. An already-warned boot, an already-granted recognizer, or a different backend must stay
// silent - the operator is warned before the prompt, and then not nagged.
func TestShouldWarnMacOSSpeechPermission(t *testing.T) {
	cases := []struct {
		name          string
		selected      bool
		authorization string
		alreadyWarned bool
		wantWarn      bool
	}{
		{"selected, not_determined, first time -> warn", true, voice.MacOSSpeechNotDetermined, false, true},
		{"selected, not_determined, already warned -> silent", true, voice.MacOSSpeechNotDetermined, true, false},
		{"selected, already authorized -> silent", true, voice.MacOSSpeechAuthorized, false, false},
		{"selected, denied -> silent (nothing pending to warn about)", true, voice.MacOSSpeechDenied, false, false},
		{"not selected -> silent", false, voice.MacOSSpeechNotDetermined, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldWarnMacOSSpeechPermission(tc.selected, tc.authorization, tc.alreadyWarned); got != tc.wantWarn {
				t.Fatalf("shouldWarnMacOSSpeechPermission = %v, want %v", got, tc.wantWarn)
			}
		})
	}
}

// TestMacOSSpeechSelected pins the selection gate: voice must be on, the whisper sidecar (which
// owns speech-to-text when enabled) must be off, and stt_backend must resolve to macos_speech.
func TestMacOSSpeechSelected(t *testing.T) {
	base := func() *core.Config {
		cfg := core.DefaultConfig()
		cfg.Voice.Enabled = true
		cfg.Voice.STTBackend = voice.BackendMacOSSpeech
		return &cfg
	}
	if !macOSSpeechSelected(base()) {
		t.Fatal("voice on + macos_speech backend must be selected")
	}
	off := base()
	off.Voice.Enabled = false
	if macOSSpeechSelected(off) {
		t.Fatal("voice off must not select macos_speech")
	}
	sidecar := base()
	sidecar.Voice.WhisperSidecarEnable = true
	if macOSSpeechSelected(sidecar) {
		t.Fatal("an enabled whisper sidecar owns speech-to-text; macos_speech must not be selected")
	}
	cloud := base()
	cloud.Voice.STTBackend = "openai"
	if macOSSpeechSelected(cloud) {
		t.Fatal("a cloud backend must not select macos_speech")
	}
}

// TestMacOSSpeechPermissionOperatorText pins the operator copy: it must name the one-time Speech
// Recognition prompt, say transcription is on-device/private, and state that declining leaves local
// transcription unavailable. No em-dashes (announcement style rule).
func TestMacOSSpeechPermissionOperatorText(t *testing.T) {
	text := macOSSpeechPermissionOperatorText()
	lower := strings.ToLower(text)
	for _, want := range []string{"speech recognition", "on-device", "system settings"} {
		if !strings.Contains(lower, want) {
			t.Errorf("operator copy must mention %q: %q", want, text)
		}
	}
	if strings.Contains(text, "—") || strings.Contains(text, "–") {
		t.Errorf("operator copy must not use em/en dashes: %q", text)
	}
}
