package core

import "path/filepath"

// The macOS Speech helper's on-disk layout is declared HERE, in the lowest package, for the same
// reason the whisper sidecar's is: two packages have to agree on it. cmd/updatecmd installs the
// helper under this directory, and internal/voice resolves it from the same path, and neither can
// import the other. A helper the installer places where the resolver never looks reports as a clean
// upgrade and an unusable backend - the exact drift TestSpeechHelperInstallRootMatchesResolver pins.
const (
	// SpeechHelperDirName is the ConfigDir-relative directory holding the bundled helper:
	// bin/roboticus-speech. It is a helper over the OS recognizer, so no model lives beside it -
	// unlike whisper, whose dir also holds a ggml model.
	SpeechHelperDirName = "speech"
	// SpeechHelperBinaryName is the roboticus-speech executable the CI job builds and the installer
	// lands. It is macOS-only (it wraps SFSpeechRecognizer), so there is no .exe variant.
	SpeechHelperBinaryName = "roboticus-speech"
)

// SpeechHelperBinaryPath is where the bundled roboticus-speech helper lives under root (ConfigDir).
func SpeechHelperBinaryPath(root string) string {
	return filepath.Join(root, SpeechHelperDirName, "bin", SpeechHelperBinaryName)
}
