// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/update"
	"runtime"
	"strings"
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
	if err := signBundledRuntimeBinaries(filepath.Join(core.ConfigDir(), "bin")); err != nil {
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

// applyEmbedderRuntimeUpdate fetches and installs the bundled embedder sidecar
// (llama-server + libs) for this platform, mirroring applyVoiceRuntimeUpdate:
// SHA256-verified against the release SHA256SUMS.txt, skipped when the recorded
// version/hash already matches an installed runtime. Like the voice runtime it
// is fetched unconditionally on upgrade so the binary is in place when the
// bundled embedder engine is active; the model GGUF is fetched separately at
// runtime (it is far too large to bundle per platform).
func applyEmbedderRuntimeUpdate(ctx context.Context, rel LatestRelease) (bool, error) {
	assetName := embedderRuntimeAssetName(rel.TagName)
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
	if state.InstalledContent.EmbedderRuntime != nil &&
		state.InstalledContent.EmbedderRuntime.Version == normalizeVersion(rel.TagName) &&
		state.InstalledContent.EmbedderRuntime.SHA256 == expectedHash &&
		embedderRuntimeInstalled(core.ConfigDir()) {
		cmdutil.PrintNote("Embedder runtime already at version %s", normalizeVersion(rel.TagName))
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
	// <ConfigDir>/embedder, so the archive's bin/ lands at embedder/bin/.
	destRoot := filepath.Join(core.ConfigDir(), embedderRuntimeSubdir)
	// Quiesce a running daemon's bundled sidecars first (Windows only) so their
	// open handles on embedder/bin do not block the in-place replacement.
	// extractEmbedderRuntime delegates to the shared extractVoiceRuntimeArchive
	// extractor, so the runtime-extract unification is preserved under the quiesce.
	if err := extractEmbedderRuntime(ctx, archivePath, assetName, destRoot); err != nil {
		return false, fmt.Errorf("extract %s: %w", assetName, brokenRuntimeArtifact(err))
	}
	if err := signBundledRuntimeBinaries(filepath.Join(destRoot, "bin")); err != nil {
		return false, fmt.Errorf("sign %s: %w", assetName, brokenRuntimeArtifact(err))
	}
	state.InstalledContent.EmbedderRuntime = &contentRecord{
		Version:     normalizeVersion(rel.TagName),
		SHA256:      expectedHash,
		InstalledAt: nowRFC3339(),
	}
	if err := saveUpdateState(state); err != nil {
		return false, err
	}
	cmdutil.PrintOK("Embedder runtime updated: %s", assetName)
	return true, nil
}

func embedderRuntimeAssetName(version string) string {
	version = strings.TrimPrefix(normalizeVersion(version), "v")
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("roboticus-embedder-%s-%s-%s%s", version, runtime.GOOS, runtime.GOARCH, ext)
}

func embedderRuntimeInstalled(root string) bool {
	server := embedderRuntimeServerName
	if runtime.GOOS == "windows" {
		server += ".exe"
	}
	_, err := os.Stat(filepath.Join(root, embedderRuntimeSubdir, "bin", server))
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

// runtimeRefreshError combines present-but-broken voice/embedder provisioning
// failures into a single fail-loud error. A degraded runtime (no local TTS /
// embeddings stuck on the n-gram floor) must never masquerade as a clean upgrade,
// so the caller surfaces this as a non-zero exit AFTER persisting state and
// running cleanup — loud, but not a half-upgrade abort. Absent/transient asset
// failures (not tagged errRuntimeArtifactBroken) are intentionally ignored here;
// they were already surfaced as warnings and do not fail the upgrade.
func runtimeRefreshError(voiceErr, embedderErr error) error {
	var failed []string
	var causes []error
	if errors.Is(voiceErr, errRuntimeArtifactBroken) {
		failed = append(failed, "voice")
		causes = append(causes, voiceErr)
	}
	if errors.Is(embedderErr, errRuntimeArtifactBroken) {
		failed = append(failed, "embedder")
		causes = append(causes, embedderErr)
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

// signBundledRuntimeBinaries ad-hoc code-signs every Mach-O binary and dylib under
// binDir on macOS. Runtime archives (the embedder llama.cpp build, the voice piper
// build) ship binaries whose code signature macOS AMFI/taskgated REJECTS once they
// are extracted to the instance runtime dir: the kernel SIGKILLs the process at exec
// ("Code Signature Invalid" / "Taskgated Invalid Signature") before it runs an
// instruction, silently bricking the bundled sidecars (embedder falls to the n-gram
// floor, the chat host is connection-refused). A fresh ad-hoc `codesign --force
// --sign -` per Mach-O file makes them runnable — the exact recovery a v1.5.0 prod
// incident needed by hand. No-op off darwin. It fails loud (the caller tags
// brokenRuntimeArtifact) so a runtime that cannot execute is never recorded as a
// clean install; a genuinely missing `codesign` warns and proceeds rather than
// aborting the whole upgrade over an absent dev tool.
func signBundledRuntimeBinaries(binDir string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	codesignPath, err := exec.LookPath("codesign")
	if err != nil {
		cmdutil.PrintNote("codesign not found; skipping runtime binary signing (bundled sidecars may fail to start)")
		return nil
	}
	return filepath.WalkDir(binDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		// Sign real files only: symlinks resolve to a target that is signed on its
		// own pass, and directories are not signable here.
		if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		machO, err := isMachOFile(path)
		if err != nil {
			return err
		}
		if !machO {
			return nil // LICENSE, model GGUFs, configs, etc. are not signable
		}
		cmd := exec.Command(codesignPath, "--force", "--sign", "-", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("codesign %s: %w: %s", filepath.Base(path), err, strings.TrimSpace(string(out)))
		}
		return nil
	})
}

// isMachOFile reports whether path begins with a Mach-O (thin or universal/fat)
// magic number, so signBundledRuntimeBinaries skips co-located non-executables
// (LICENSE, model GGUFs, JSON). The four raw bytes are compared in both byte orders
// because a thin arm64/x86-64 image is little-endian on disk while a fat header is
// big-endian.
func isMachOFile(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false, nil // shorter than 4 bytes: not Mach-O
	}
	switch binary.BigEndian.Uint32(magic[:]) {
	case 0xFEEDFACE, 0xFEEDFACF, // MH_MAGIC / MH_MAGIC_64 (big-endian on disk)
		0xCEFAEDFE, 0xCFFAEDFE, // MH_CIGAM / MH_CIGAM_64 (little-endian thin image on disk)
		0xCAFEBABE, 0xBEBAFECA: // FAT_MAGIC / FAT_CIGAM (universal binary)
		return true, nil
	}
	return false, nil
}
