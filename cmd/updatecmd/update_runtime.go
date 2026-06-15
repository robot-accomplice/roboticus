// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"context"
	"fmt"
	"io/fs"
	"os"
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
		return false, fmt.Errorf("%s verification failed: %w", assetName, err)
	}
	if err := extractVoiceRuntimeArchive(archivePath, assetName, core.ConfigDir()); err != nil {
		return false, fmt.Errorf("extract %s: %w", assetName, err)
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
		return false, fmt.Errorf("%s verification failed: %w", assetName, err)
	}
	// Reuse the generic, traversal-safe archive extractor (shared with the voice
	// runtime pending the tracked internal/update unification). Destination is
	// <ConfigDir>/embedder, so the archive's bin/ lands at embedder/bin/.
	destRoot := filepath.Join(core.ConfigDir(), embedderRuntimeSubdir)
	if err := extractVoiceRuntimeArchive(archivePath, assetName, destRoot); err != nil {
		return false, fmt.Errorf("extract %s: %w", assetName, err)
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
	e := update.Extractor{Kind: "voice runtime", Mode: voiceRuntimeFileMode}
	if strings.HasSuffix(assetName, ".zip") {
		return e.Zip(archivePath, destRoot)
	}
	return e.TarGz(archivePath, destRoot)
}

func voiceRuntimeFileMode(name string) fs.FileMode {
	clean := filepath.ToSlash(filepath.Clean(name))
	if clean == "bin/"+voiceRuntimePiperName || clean == "bin/"+voiceRuntimePiperName+".exe" {
		return 0o755
	}
	return 0o644
}
