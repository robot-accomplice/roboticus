package llm

import (
	"path/filepath"
	"runtime"
)

// The bundled whisper.cpp sidecar's on-disk layout, beside the port helpers for the
// same reason: two packages have to agree on it. The daemon provisions and launches
// these files, and internal/voice's readiness check has to answer "can this box
// transcribe at all?" from the same paths. A per-package copy of "where does
// whisper-server live" is how a working box gets reported as broken (or a broken one
// as working), which is the exact failure internal/voice/readiness.go was written to
// end.
const (
	// WhisperSidecarDirName is the instance-local directory holding the bundled
	// whisper.cpp artifacts: bin/whisper-server and the pinned ggml model. It is
	// separate from the embedder dir because whisper.cpp is a different engine with a
	// different binary and a different model family, and because the in-place runtime
	// upgrade that quiesces the llama.cpp sidecars must not sweep whisper's files.
	WhisperSidecarDirName = "whisper"
	// WhisperServerBinaryName is the whisper.cpp HTTP server executable.
	WhisperServerBinaryName = "whisper-server"
)

// WhisperSidecarBinaryPath is where the bundled whisper-server lives, instance-local
// so a --config test instance never runs the operator's production sidecar. Like
// llama-server it is installed by packaging rather than downloaded at runtime: absent
// binary means the sidecar stays down and says so.
func WhisperSidecarBinaryPath(instanceDir string) string {
	name := WhisperServerBinaryName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(instanceDir, WhisperSidecarDirName, "bin", name)
}

// WhisperSidecarModelPath is where the pinned ggml model is provisioned to. The
// filename is flattened through SafeArtifactBasename for the same reason the GGUF
// destination is: the spec's file name comes from a remote catalog and must never
// escape the directory it is joined onto.
func WhisperSidecarModelPath(instanceDir, file string) string {
	return filepath.Join(instanceDir, WhisperSidecarDirName, SafeArtifactBasename(file))
}
