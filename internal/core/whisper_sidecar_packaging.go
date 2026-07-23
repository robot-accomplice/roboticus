package core

import (
	"os"
	"path/filepath"
	"runtime"
)

// The bundled whisper.cpp sidecar's on-disk layout is declared HERE, in the lowest
// package, for the same reason BundledRuntimeName is: three packages have to agree on
// it. internal/daemon provisions and launches these files, internal/voice's readiness
// check answers "can this box transcribe at all?" from the same paths, and config
// validation has to decide whether enabling the sidecar can possibly work - and core
// cannot import either of the other two. internal/llm derives its own whisper path
// helpers from these constants rather than restating them.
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

// WhisperSidecarBinaryPath is where the bundled whisper-server lives, instance-local so
// a --config test instance never runs the operator's production sidecar.
func WhisperSidecarBinaryPath(instanceDir string) string {
	name := WhisperServerBinaryName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(instanceDir, WhisperSidecarDirName, "bin", name)
}

// WhisperSidecarPackagedForPlatform reports whether a roboticus release carries a
// whisper-server asset for the platform this binary was built for.
//
// It exists because "enabled" and "can exist" are different questions and the config
// surface must not answer the second with the first. whisper.cpp publishes prebuilt
// whisper-server binaries for Linux (x64, arm64) and Windows x64 only; its sole macOS
// asset is an xcframework library bundle, which is not a server executable. The release
// pipeline packages exactly the platforms upstream ships (.github/workflows/release.yml,
// "Build bundled whisper sidecar runtime"), so on macOS there is nothing for `roboticus
// upgrade` to install and the daemon would find no binary.
//
// Keep this list and the release workflow's platform case in step: a platform added
// there must be added here, or the flag stays refused on a box that can in fact run it.
func WhisperSidecarPackagedForPlatform() bool {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64", "linux/arm64", "windows/amd64":
		return true
	default:
		return false
	}
}

// whisperSidecarPackaged is the platform predicate as config validation sees it. It is
// a var rather than a direct call for the same reason whisperReadinessProbeTimeout is a
// var: the rule has two branches that matter (a platform the release packages, and one
// it does not), and which branch a test would otherwise take depends on the machine
// running it - green on CI's linux and red on a maintainer's mac, or the reverse.
// Production always reads WhisperSidecarPackagedForPlatform; this is not a config knob.
var whisperSidecarPackaged = WhisperSidecarPackagedForPlatform

// whisperSidecarBinaryPresent reports whether a whisper-server is actually installed for
// this config's instance. It is the escape hatch on WhisperSidecarPackagedForPlatform:
// the rule that refuses the flag exists to stop an operator enabling a capability that
// CANNOT exist on their box, not to stop one who built whisper-server themselves and put
// it where the daemon looks. A binary on disk is proof the capability exists, so the
// refusal lifts.
func (c *Config) whisperSidecarBinaryPresent() bool {
	_, err := os.Stat(WhisperSidecarBinaryPath(InstanceDir(c)))
	return err == nil
}
