package llm

// The bundled whisper.cpp sidecar's loopback ports. They live beside
// SidecarPortFromEnv / SidecarBaseURL - the one place every bundled sidecar's
// process port is declared - because two packages have to agree on them: the
// daemon binds them, and internal/voice derives the transcriber's base URL from
// them. A per-package copy is how those two drift into talking past each other.
const (
	// DefaultWhisperSidecarPort is the endpoint the TRANSCRIBER talks to. The
	// daemon serves it itself rather than pointing the transcriber straight at
	// whisper-server: stock whisper-server cannot report which model it loaded, so
	// the daemon fronts it with an endpoint that answers /health with the model it
	// actually launched and forwards every other path upstream. Distinct from the
	// embedder's 11435 and the chat sidecar's 11436 so the three never collide.
	DefaultWhisperSidecarPort = 11437
	// DefaultWhisperUpstreamPort is whisper-server's OWN loopback port. It is
	// private to the daemon: only the attesting endpoint above calls it.
	DefaultWhisperUpstreamPort = 11438
)

// EnvWhisperSidecarPort / EnvWhisperUpstreamPort override the two ports above,
// for the same reason EnvEmbedderPort and EnvChatSidecarPort exist: a co-located
// test/soak daemon must not collide with a production daemon's sidecar ports.
// Production never sets them.
const (
	EnvWhisperSidecarPort  = "ROBOTICUS_WHISPER_SIDECAR_PORT"
	EnvWhisperUpstreamPort = "ROBOTICUS_WHISPER_UPSTREAM_PORT"
)

// WhisperSidecarPort is the effective transcriber-facing port: the daemon binds
// it, internal/voice dials it, and both resolve it through this one function so
// an override can never be honored on one side only.
func WhisperSidecarPort() int {
	return SidecarPortFromEnv(EnvWhisperSidecarPort, DefaultWhisperSidecarPort)
}

// WhisperUpstreamPort is the effective port whisper-server itself listens on.
func WhisperUpstreamPort() int {
	return SidecarPortFromEnv(EnvWhisperUpstreamPort, DefaultWhisperUpstreamPort)
}

// WhisperSidecarBaseURL is the loopback base URL of the transcriber-facing
// endpoint. voice.ConfigFromCore hands this to the sidecar transcriber.
func WhisperSidecarBaseURL() string {
	return SidecarBaseURL(WhisperSidecarPort())
}
