package mediadevices

import (
	"path/filepath"
	"runtime"
)

// The bundled ffmpeg runtime's on-disk layout is declared HERE so the two
// packages that must agree on it cannot drift: cmd/updatecmd installs the
// binary under this directory, and ResolveFFmpeg (below, in this package)
// prefers it. It mirrors the whisper/embedder path helpers - a
// <runtimeDir>/<runtime>/bin/<exe> convention - but lives in mediadevices
// rather than core because ffmpeg's resolver is the mediadevices seam, not a
// config-validation concern like the whisper sidecar.
const (
	// FFmpegRuntimeDirName is the runtimeDir-relative directory holding the
	// bundled ffmpeg binary: bin/ffmpeg. It is separate from the whisper and
	// embedder dirs because the in-place runtime upgrade that quiesces those
	// sidecars must not sweep ffmpeg's binary.
	FFmpegRuntimeDirName = "ffmpeg"
	// FFmpegBinaryName is the ffmpeg executable the release packages and the
	// installer lands under FFmpegRuntimeDirName/bin. It reuses the same name
	// the PATH lookup uses so both refer to one declaration.
	FFmpegBinaryName = ffmpegBinary
)

// BundledFFmpegPath is where the bundled ffmpeg binary lives under runtimeDir
// (the running instance's ConfigDir). It is the ONE declaration of that
// location, shared by the installer that places the binary and the resolver
// that prefers it, so the two cannot drift. On Windows the binary carries the
// .exe suffix, exactly as the sidecar path helpers do.
func BundledFFmpegPath(runtimeDir string) string {
	name := FFmpegBinaryName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(runtimeDir, FFmpegRuntimeDirName, "bin", name)
}
