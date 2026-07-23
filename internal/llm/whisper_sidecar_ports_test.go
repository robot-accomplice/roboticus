package llm

import "testing"

// TestWhisperSidecarPorts_AreDistinctAndPinned nails down the two port numbers
// themselves.
//
// Nothing else could: the daemon binds WhisperSidecarPort() and internal/voice dials
// WhisperSidecarBaseURL(), and every existing test compares one helper against the
// other. If WhisperSidecarBaseURL started returning the UPSTREAM port, both sides would
// agree and every one of those tests would still pass - while the transcriber talked
// straight to whisper-server, which attests nothing, and the daemon's endpoint sat
// unused. The distinctness of the three sidecar ports is load-bearing for the same
// reason: two sidecars sharing a port means one of them silently loses the bind.
func TestWhisperSidecarPorts_AreDistinctAndPinned(t *testing.T) {
	if DefaultWhisperSidecarPort != 11437 {
		t.Errorf("DefaultWhisperSidecarPort = %d, want 11437: it is the transcriber-facing endpoint an installed daemon already binds", DefaultWhisperSidecarPort)
	}
	if DefaultWhisperUpstreamPort != 11438 {
		t.Errorf("DefaultWhisperUpstreamPort = %d, want 11438", DefaultWhisperUpstreamPort)
	}
	if DefaultWhisperSidecarPort == DefaultWhisperUpstreamPort {
		t.Fatal("the transcriber-facing port must differ from whisper-server's own port; sharing them removes the attesting endpoint entirely")
	}
	for name, port := range map[string]int{
		"DefaultChatSidecarPort": DefaultChatSidecarPort,
		"DefaultSidecarPort":     DefaultSidecarPort,
	} {
		if port == DefaultWhisperSidecarPort || port == DefaultWhisperUpstreamPort {
			t.Errorf("%s (%d) collides with a whisper sidecar port", name, port)
		}
	}
	if want := SidecarBaseURL(DefaultWhisperSidecarPort); WhisperSidecarBaseURL() != want {
		t.Errorf("WhisperSidecarBaseURL() = %q, want the TRANSCRIBER-facing endpoint %q", WhisperSidecarBaseURL(), want)
	}
}
