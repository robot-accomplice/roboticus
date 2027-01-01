package llm

import (
	"path/filepath"

	"roboticus/internal/core"
)

// The bundled whisper.cpp sidecar's on-disk layout is DECLARED in internal/core
// (whisper_sidecar_packaging.go), not here: config validation has to decide whether
// enabling the sidecar can possibly work on this box, and core cannot import this
// package. What lives here is the one path that needs an llm-owned rule -
// SafeArtifactBasename on the model file - plus aliases so callers already reaching for
// the layout through llm keep one declaration behind them rather than a second copy.
const (
	// WhisperSidecarDirName is the instance-local directory holding the bundled
	// whisper.cpp artifacts: bin/whisper-server and the pinned ggml model.
	WhisperSidecarDirName = core.WhisperSidecarDirName
	// WhisperServerBinaryName is the whisper.cpp HTTP server executable.
	WhisperServerBinaryName = core.WhisperServerBinaryName
)

// WhisperSidecarBinaryPath is where the bundled whisper-server lives, instance-local so
// a --config test instance never runs the operator's production sidecar. Like
// llama-server it is installed by packaging rather than downloaded at runtime, and the
// release carries an asset only for the platforms whisper.cpp publishes a whisper-server
// for (core.WhisperSidecarPackagedForPlatform); an absent binary means the sidecar stays
// down and says so.
func WhisperSidecarBinaryPath(instanceDir string) string {
	return core.WhisperSidecarBinaryPath(instanceDir)
}

// WhisperSidecarModelPath is where the pinned ggml model is provisioned to. The
// filename is flattened through SafeArtifactBasename for the same reason the GGUF
// destination is: the spec's file name comes from a remote catalog and must never
// escape the directory it is joined onto.
func WhisperSidecarModelPath(instanceDir, file string) string {
	return filepath.Join(instanceDir, WhisperSidecarDirName, SafeArtifactBasename(file))
}
