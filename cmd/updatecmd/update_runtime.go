// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/mediadevices"
	"roboticus/internal/update"
	"runtime"
	"strings"
)

// The bundled runtime layout constants live beside the bundledSidecarRuntime specs that
// consume them: each names an install root under ConfigDir and the binary that must land
// in its bin/ dir. Declaring them here rather than in update.go keeps the runtime
// provisioning responsibility - and the file-size cap - coherent.
const (
	voiceRuntimePiperName       = "piper"
	voiceRuntimePiperModelName  = "en_US-lessac-low.onnx"
	voiceRuntimePiperConfigName = voiceRuntimePiperModelName + ".json"

	// embedderRuntimeSubdir is the install root for the bundled embedder sidecar
	// (under ConfigDir), and embedderRuntimeServerName the llama-server binary it
	// must contain — both matching internal/llm.SidecarBinaryPath.
	embedderRuntimeSubdir     = "embedder"
	embedderRuntimeServerName = "llama-server"

	// whisperRuntimeSubdir is the install root for the bundled whisper.cpp speech-to-text
	// sidecar (under ConfigDir), matching core.WhisperSidecarDirName; the binary it must
	// contain is core.WhisperServerBinaryName, which is what the daemon launches.
	whisperRuntimeSubdir = core.WhisperSidecarDirName

	// speechRuntimeSubdir is the install root for the macOS on-device Speech helper (under
	// ConfigDir), matching core.SpeechHelperDirName; the binary it must contain is
	// core.SpeechHelperBinaryName, which internal/voice resolves at transcription time.
	speechRuntimeSubdir     = core.SpeechHelperDirName
	speechRuntimeServerName = core.SpeechHelperBinaryName

	// ffmpegRuntimeSubdir is the install root for the bundled ffmpeg binary (under
	// ConfigDir), matching mediadevices.FFmpegRuntimeDirName; the binary it must contain is
	// mediadevices.FFmpegBinaryName, which mediadevices.ResolveFFmpeg prefers at capture time.
	// Unlike whisper (which upstream publishes for Linux/Windows only), a static ffmpeg
	// exists for every platform, so the release carries this asset on all of them.
	ffmpegRuntimeSubdir     = mediadevices.FFmpegRuntimeDirName
	ffmpegRuntimeServerName = mediadevices.FFmpegBinaryName
)

func applyVoiceRuntimeUpdate(ctx context.Context, rel LatestRelease) (bool, error) {
	assetName := voiceRuntimeAssetName(rel.TagName)
	asset, err := findAsset(rel, assetName)
	if err != nil {
		return false, err
	}
	checksumAsset, err := findAsset(rel, "SHA256SUMS.txt")
	if err != nil {
		return false, fmt.Errorf("release %s missing SHA256SUMS.txt: %w", rel.TagName, err)
	}
	checksumPath, err := downloadReleaseAsset(ctx, checksumAsset)
	if err != nil {
		return false, fmt.Errorf("failed to download checksums: %w", err)
	}
	defer func() { _ = os.Remove(checksumPath) }()
	checksums, err := update.ParseChecksumFile(checksumPath)
	if err != nil {
		return false, fmt.Errorf("failed to parse checksums: %w", err)
	}
	expectedHash, ok := checksums[assetName]
	if !ok {
		return false, fmt.Errorf("SHA256SUMS.txt has no entry for %s", assetName)
	}
	state, err := loadUpdateState()
	if err != nil {
		return false, err
	}
	if state.InstalledContent.VoiceRuntime != nil &&
		state.InstalledContent.VoiceRuntime.Version == normalizeVersion(rel.TagName) &&
		state.InstalledContent.VoiceRuntime.SHA256 == expectedHash &&
		voiceRuntimeInstalled(core.ConfigDir()) {
		cmdutil.PrintNote("Voice runtime already at version %s", normalizeVersion(rel.TagName))
		return false, nil
	}
	archivePath, err := downloadReleaseAsset(ctx, asset)
	if err != nil {
		return false, fmt.Errorf("failed to download %s: %w", assetName, err)
	}
	defer func() { _ = os.Remove(archivePath) }()
	if err := update.VerifyChecksum(archivePath, expectedHash); err != nil {
		return false, fmt.Errorf("%s verification failed: %w", assetName, brokenRuntimeArtifact(err))
	}
	if err := extractVoiceRuntimeArchive(archivePath, assetName, core.ConfigDir()); err != nil {
		return false, fmt.Errorf("extract %s: %w", assetName, runtimeExtractFailure(err))
	}
	if err := llm.EnsureRuntimeBinariesSigned(filepath.Join(core.ConfigDir(), "bin")); err != nil {
		return false, fmt.Errorf("sign %s: %w", assetName, brokenRuntimeArtifact(err))
	}
	state.InstalledContent.VoiceRuntime = &contentRecord{
		Version:     normalizeVersion(rel.TagName),
		SHA256:      expectedHash,
		InstalledAt: nowRFC3339(),
	}
	if err := saveUpdateState(state); err != nil {
		return false, err
	}
	cmdutil.PrintOK("Voice runtime updated: %s", assetName)
	return true, nil
}

// bundledSidecarRuntime describes one packaged sidecar runtime the upgrade installs
// under its own subdirectory of ConfigDir. The embedder (llama-server) and whisper
// (whisper-server) runtimes differ ONLY in these values, so they share one installer:
// a second copy of the fetch/verify/skip-if-current/extract/sign/record sequence is
// where the two would drift on the next change to any step in it.
type bundledSidecarRuntime struct {
	// label names the runtime in operator output ("Embedder", "Whisper").
	label string
	// assetPrefix is the release asset's name up to the version ("roboticus-embedder").
	assetPrefix string
	// subdir is the install root under ConfigDir; serverName is the executable the
	// archive must land in <subdir>/bin, and whose presence means "installed".
	subdir     string
	serverName string
	// record reaches the state entry recording what is installed, so the shared
	// installer can read the skip check and write the result through one accessor.
	record func(*updateState) **contentRecord
}

var (
	embedderSidecarRuntime = bundledSidecarRuntime{
		label:       "Embedder",
		assetPrefix: "roboticus-embedder",
		subdir:      embedderRuntimeSubdir,
		serverName:  embedderRuntimeServerName,
		record:      func(s *updateState) **contentRecord { return &s.InstalledContent.EmbedderRuntime },
	}
	whisperSidecarRuntime = bundledSidecarRuntime{
		label:       "Whisper",
		assetPrefix: "roboticus-whisper",
		subdir:      whisperRuntimeSubdir,
		serverName:  core.WhisperServerBinaryName,
		record:      func(s *updateState) **contentRecord { return &s.InstalledContent.WhisperRuntime },
	}
	// The macOS Speech helper is bundled exactly like the whisper sidecar: a pinned,
	// SHA256-verified archive containing bin/roboticus-speech, ad-hoc signed at install. The
	// release carries the asset only for darwin (Speech.framework is macOS-only, so the CI job
	// builds it on a Mac runner); on every other platform findAsset reports it absent, which is a
	// warning rather than a broken upgrade, exactly as whisper is absent on macOS.
	speechSidecarRuntime = bundledSidecarRuntime{
		label:       "Speech",
		assetPrefix: "roboticus-speech",
		subdir:      speechRuntimeSubdir,
		serverName:  speechRuntimeServerName,
		record:      func(s *updateState) **contentRecord { return &s.InstalledContent.SpeechRuntime },
	}
	// The bundled ffmpeg binary is provisioned exactly like the other sidecars: a pinned,
	// SHA256-verified archive containing bin/ffmpeg, ad-hoc signed at install so the mac
	// binary runs. Unlike whisper it is present on EVERY platform (a static ffmpeg exists
	// for each), so findAsset finds it everywhere and there is no platform-absent case.
	ffmpegSidecarRuntime = bundledSidecarRuntime{
		label:       "FFmpeg",
		assetPrefix: "roboticus-ffmpeg",
		subdir:      ffmpegRuntimeSubdir,
		serverName:  ffmpegRuntimeServerName,
		record:      func(s *updateState) **contentRecord { return &s.InstalledContent.FFmpegRuntime },
	}
)

// applyEmbedderRuntimeUpdate fetches and installs the bundled embedder sidecar
// (llama-server + libs) for this platform.
func applyEmbedderRuntimeUpdate(ctx context.Context, rel LatestRelease) (bool, error) {
	return applyBundledSidecarRuntimeUpdate(ctx, rel, embedderSidecarRuntime)
}

// applyWhisperRuntimeUpdate fetches and installs the bundled whisper.cpp speech-to-text
// sidecar (whisper-server + libs) for this platform. The release carries the asset only
// for platforms whisper.cpp publishes a whisper-server for
// (core.WhisperSidecarPackagedForPlatform); elsewhere findAsset reports it absent, which
// is a warning rather than a broken upgrade, and config validation independently refuses
// to let the sidecar be enabled on such a box.
func applyWhisperRuntimeUpdate(ctx context.Context, rel LatestRelease) (bool, error) {
	return applyBundledSidecarRuntimeUpdate(ctx, rel, whisperSidecarRuntime)
}

// applySpeechRuntimeUpdate fetches and installs the macOS on-device Speech helper
// (roboticus-speech). The release carries the asset only for darwin (Speech.framework is
// macOS-only); elsewhere findAsset reports it absent, a warning rather than a broken upgrade,
// and config validation independently refuses macos_speech on a non-darwin box.
func applySpeechRuntimeUpdate(ctx context.Context, rel LatestRelease) (bool, error) {
	return applyBundledSidecarRuntimeUpdate(ctx, rel, speechSidecarRuntime)
}

// applyFFmpegRuntimeUpdate fetches and installs the bundled ffmpeg binary for this
// platform. ffmpeg is preferred but not mandatory: an operator's configured or PATH
// ffmpeg still resolves (mediadevices.ResolveFFmpeg), so a failure here degrades to
// whatever ffmpeg the box already has rather than disabling capture outright.
func applyFFmpegRuntimeUpdate(ctx context.Context, rel LatestRelease) (bool, error) {
	return applyBundledSidecarRuntimeUpdate(ctx, rel, ffmpegSidecarRuntime)
}

// applyBundledSidecarRuntimeUpdate installs one packaged sidecar runtime, mirroring
// applyVoiceRuntimeUpdate: SHA256-verified against the release SHA256SUMS.txt, skipped
// when the recorded version/hash already matches an installed runtime. Like the voice
// runtime the binary is fetched unconditionally on upgrade so it is in place when the
// engine is turned on; the model weights are fetched separately at runtime (far too
// large to bundle per platform).
func applyBundledSidecarRuntimeUpdate(ctx context.Context, rel LatestRelease, spec bundledSidecarRuntime) (bool, error) {
	assetName := bundledSidecarAssetName(spec.assetPrefix, rel.TagName)
	asset, err := findAsset(rel, assetName)
	if err != nil {
		return false, err
	}
	checksumAsset, err := findAsset(rel, "SHA256SUMS.txt")
	if err != nil {
		return false, fmt.Errorf("release %s missing SHA256SUMS.txt: %w", rel.TagName, err)
	}
	checksumPath, err := downloadReleaseAsset(ctx, checksumAsset)
	if err != nil {
		return false, fmt.Errorf("failed to download checksums: %w", err)
	}
	defer func() { _ = os.Remove(checksumPath) }()
	checksums, err := update.ParseChecksumFile(checksumPath)
	if err != nil {
		return false, fmt.Errorf("failed to parse checksums: %w", err)
	}
	expectedHash, ok := checksums[assetName]
	if !ok {
		return false, fmt.Errorf("SHA256SUMS.txt has no entry for %s", assetName)
	}
	state, err := loadUpdateState()
	if err != nil {
		return false, err
	}
	installed := spec.record(&state)
	if *installed != nil &&
		(*installed).Version == normalizeVersion(rel.TagName) &&
		(*installed).SHA256 == expectedHash &&
		bundledSidecarRuntimeInstalled(core.ConfigDir(), spec) {
		cmdutil.PrintNote("%s runtime already at version %s", spec.label, normalizeVersion(rel.TagName))
		return false, nil
	}
	archivePath, err := downloadReleaseAsset(ctx, asset)
	if err != nil {
		return false, fmt.Errorf("failed to download %s: %w", assetName, err)
	}
	defer func() { _ = os.Remove(archivePath) }()
	if err := update.VerifyChecksum(archivePath, expectedHash); err != nil {
		return false, fmt.Errorf("%s verification failed: %w", assetName, brokenRuntimeArtifact(err))
	}
	// Reuse the generic, traversal-safe archive extractor (shared with the voice
	// runtime pending the tracked internal/update unification). Destination is
	// <ConfigDir>/<subdir>, so the archive's bin/ lands at <subdir>/bin/.
	destRoot := filepath.Join(core.ConfigDir(), spec.subdir)
	// Quiesce a running daemon's bundled sidecars first (Windows only) so their
	// open handles on <subdir>/bin do not block the in-place replacement.
	// extractEmbedderRuntime delegates to the shared extractVoiceRuntimeArchive
	// extractor, so the runtime-extract unification is preserved under the quiesce.
	if err := extractEmbedderRuntime(ctx, archivePath, assetName, destRoot); err != nil {
		return false, fmt.Errorf("extract %s: %w", assetName, brokenRuntimeArtifact(err))
	}
	if err := llm.EnsureRuntimeBinariesSigned(filepath.Join(destRoot, "bin")); err != nil {
		return false, fmt.Errorf("sign %s: %w", assetName, brokenRuntimeArtifact(err))
	}
	*installed = &contentRecord{
		Version:     normalizeVersion(rel.TagName),
		SHA256:      expectedHash,
		InstalledAt: nowRFC3339(),
	}
	if err := saveUpdateState(state); err != nil {
		return false, err
	}
	cmdutil.PrintOK("%s runtime updated: %s", spec.label, assetName)
	return true, nil
}

func bundledSidecarAssetName(prefix, version string) string {
	version = strings.TrimPrefix(normalizeVersion(version), "v")
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("%s-%s-%s-%s%s", prefix, version, runtime.GOOS, runtime.GOARCH, ext)
}

func bundledSidecarRuntimeInstalled(root string, spec bundledSidecarRuntime) bool {
	server := spec.serverName
	if runtime.GOOS == "windows" {
		server += ".exe"
	}
	_, err := os.Stat(filepath.Join(root, spec.subdir, "bin", server))
	return err == nil
}

func voiceRuntimeInstalled(root string) bool {
	piperName := voiceRuntimePiperName
	if runtime.GOOS == "windows" {
		piperName += ".exe"
	}
	required := []string{
		filepath.Join(root, "bin", piperName),
		filepath.Join(root, "models", "piper", voiceRuntimePiperModelName),
		filepath.Join(root, "models", "piper", voiceRuntimePiperConfigName),
	}
	for _, path := range required {
		if _, err := os.Stat(path); err != nil {
			return false
		}
	}
	return true
}

func voiceRuntimeAssetName(version string) string {
	version = strings.TrimPrefix(normalizeVersion(version), "v")
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("roboticus-voice-piper-%s-%s-%s%s", version, runtime.GOOS, runtime.GOARCH, ext)
}

// extractVoiceRuntimeArchive unpacks the piper voice runtime into destRoot via
// the shared internal/update extractor, applying the executable-aware mode
// policy (so the piper binary keeps its 0o755 bit).
func extractVoiceRuntimeArchive(archivePath, assetName, destRoot string) error {
	e := update.Extractor{Kind: "voice runtime", Mode: bundledRuntimeFileMode}
	if strings.HasSuffix(assetName, ".zip") {
		return e.Zip(archivePath, destRoot)
	}
	return e.TarGz(archivePath, destRoot)
}

// errRuntimeArtifactBroken marks a runtime (embedder/voice) provisioning failure
// where the release artifact WAS present and downloaded but then failed to
// install — checksum verification or archive extraction failed. This is a real
// defect (corrupt asset, or an extractor that can't handle a valid archive — the
// dylib-symlink case that silently dropped the embedder to the n-gram floor) and
// must fail loud. It is deliberately distinct from a merely absent or
// undownloadable asset, which stays a non-fatal warning in default mode, matching
// the content-pack convention so a transient registry/release outage never bricks
// a routine binary upgrade.
var errRuntimeArtifactBroken = errors.New("runtime artifact present but failed to install")

// brokenRuntimeArtifact tags err as a present-but-broken runtime artifact failure
// (see errRuntimeArtifactBroken) while preserving the underlying cause.
func brokenRuntimeArtifact(err error) error {
	return errors.Join(errRuntimeArtifactBroken, err)
}

// runtimeExtractFailure classifies a runtime (embedder/voice) EXTRACTION error. A
// transient file-lock — the target binary is held open by the running Roboticus daemon
// or a sidecar, the normal case when upgrading on Windows without stopping first (Windows
// cannot overwrite an in-use file) — is NOT a broken artifact. It is retryable after a
// stop, so it stays a non-fatal warning (matching the absent/transient-asset convention)
// with an actionable hint; the binary upgrade still completes, with embeddings on the
// n-gram fallback until re-provisioned. A genuine failure (corrupt asset, bad extractor)
// is tagged errRuntimeArtifactBroken and fails loud.
func runtimeExtractFailure(err error) error {
	if isFileInUseErr(err) {
		return fmt.Errorf("%w (held by the running Roboticus; stop it (`roboticus daemon stop`) and re-run `roboticus upgrade all` to finish provisioning)", err)
	}
	return brokenRuntimeArtifact(err)
}

// runtimeRefreshError combines present-but-broken voice/embedder/whisper/speech/ffmpeg
// provisioning failures into a single fail-loud error. A degraded runtime (no local TTS /
// embeddings stuck on the n-gram floor / no bundled speech-to-text / no on-device mac
// transcription / a corrupt bundled ffmpeg) must never masquerade as a clean upgrade, so the
// caller surfaces this as a non-zero exit AFTER persisting state and running cleanup - loud,
// but not a half-upgrade abort. Absent/transient asset failures (not tagged
// errRuntimeArtifactBroken) are intentionally ignored here; they were already surfaced as
// warnings and do not fail the upgrade, which is also what a platform with no packaged
// whisper-server (or no macOS Speech helper off darwin) produces. A broken ffmpeg is tagged
// only when the asset was present and failed to install, so a mere absent/transient ffmpeg
// asset stays a warning and capture falls back to a configured or PATH ffmpeg.
func runtimeRefreshError(voiceErr, embedderErr, whisperErr, speechErr, ffmpegErr error) error {
	var failed []string
	var causes []error
	for _, candidate := range []struct {
		name string
		err  error
	}{
		{"voice", voiceErr},
		{"embedder", embedderErr},
		{"whisper", whisperErr},
		{"speech", speechErr},
		{"ffmpeg", ffmpegErr},
	} {
		if errors.Is(candidate.err, errRuntimeArtifactBroken) {
			failed = append(failed, candidate.name)
			causes = append(causes, candidate.err)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return fmt.Errorf("%s runtime provisioning failed; the agent runs degraded until re-provisioned: %w",
		strings.Join(failed, " and "), errors.Join(causes...))
}

// bundledRuntimeFileMode is the executable-aware mode policy shared by the voice
// (piper) and embedder (llama-server) runtime extractions: any file the archive
// lands under bin/ is a runtime binary and MUST be executable (0755), everything
// else is 0644. The prior policy only marked the piper binary executable, so the
// embedder's bin/llama-server was written 0644 and the chat sidecar's spawn failed
// "permission denied" — silently degrading the local runtime to cloud/n-gram. A
// 0755 bit on a co-located dylib is harmless (the loader ignores it).
func bundledRuntimeFileMode(name string) fs.FileMode {
	clean := filepath.ToSlash(filepath.Clean(name))
	if strings.HasPrefix(clean, "bin/") {
		return 0o755
	}
	return 0o644
}

// Runtime binary ad-hoc code-signing lives in internal/llm
// (EnsureRuntimeBinariesSigned): it is shared between install-time provisioning
// here and the daemon's pre-spawn self-heal so both repair a runtime-invalid
// signature the same way.
