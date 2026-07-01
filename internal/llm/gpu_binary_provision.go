package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/update"
)

// LlamaCppReleaseTag pins the llama.cpp release the GPU (Vulkan) chat-host binary
// is fetched from at install/repair time. It MUST stay in sync with LLAMA_TAG in
// .github/workflows/release.yml and the SHA256 pins below; the release workflow and
// this provisioner are two consumers of the same pinned assets, and
// TestGPUBinaryPinsMatchReleaseWorkflow fails the build if they drift.
const LlamaCppReleaseTag = "b9632"

// llamaCppReleaseBaseURL is the GitHub release download base. A package var (not a
// const) so a test can point it at an httptest server serving a crafted archive.
var llamaCppReleaseBaseURL = "https://github.com/ggml-org/llama.cpp/releases/download/" + LlamaCppReleaseTag

// gpuBinaryAsset is a fetchable GPU llama-server release archive for one platform:
// its file name and the SHA256 it is verified against before extraction.
type gpuBinaryAsset struct {
	name   string
	sha256 string
}

// resolveGPUBinaryAsset returns the GPU (Vulkan) llama-server archive for the
// running platform, or ok=false when there is no separate GPU binary to fetch
// (macOS uses Metal built into the CPU binary; other platforms are CPU-only).
// Vulkan is the cross-vendor backend (NVIDIA/AMD/Intel), so it is the single
// platform-specific package fetched today; vendor-specific CUDA/ROCm packages can
// slot in here keyed by detected GPU vendor WITHOUT changing the fetch/verify/
// extract mechanism below.
func resolveGPUBinaryAsset() (gpuBinaryAsset, bool) {
	return gpuBinaryAssetForPlatform(runtime.GOOS, runtime.GOARCH)
}

// gpuBinaryAssetForPlatform is resolveGPUBinaryAsset keyed by an explicit platform,
// so the pin table can be exercised for every target from a single test host.
func gpuBinaryAssetForPlatform(goos, goarch string) (gpuBinaryAsset, bool) {
	switch goos + "/" + goarch {
	case "linux/amd64":
		return gpuBinaryAsset{"llama-" + LlamaCppReleaseTag + "-bin-ubuntu-vulkan-x64.tar.gz", "c87a0508dbd87ef8eb5f3841f0a4d85a5ee3a6e716b4c208d20a08def8f79fb9"}, true
	case "linux/arm64":
		return gpuBinaryAsset{"llama-" + LlamaCppReleaseTag + "-bin-ubuntu-vulkan-arm64.tar.gz", "56be780d59e24ddd28328d9dcd432e02d9620fe731d95f85e188933acd58381d"}, true
	case "windows/amd64":
		return gpuBinaryAsset{"llama-" + LlamaCppReleaseTag + "-bin-win-vulkan-x64.zip", "90b914ff48167370190477ff3f54fd2c4eb034a305b943913eaa310eda78793d"}, true
	default:
		return gpuBinaryAsset{}, false
	}
}

// GPUBinaryProvisionable reports whether this platform has a fetchable GPU binary,
// so a missing bin-gpu is a repairable condition rather than "not applicable"
// (macOS/CPU platforms return false).
func GPUBinaryProvisionable() bool {
	_, ok := resolveGPUBinaryAsset()
	return ok
}

func gpuServerBinaryName() string {
	if runtime.GOOS == "windows" {
		return "llama-server.exe"
	}
	return "llama-server"
}

// ProvisionGPUBinary fetches, verifies, and extracts the platform GPU (Vulkan)
// llama-server into the instance's bin-gpu dir when it is not already present. It
// returns provisioned=true only when it deployed the binary on this call, and is a
// no-op (false, nil) when the platform has no GPU binary (macOS/CPU) or the binary
// is already deployed. The keeps-the-main-package-light path: the release ships
// without every GPU variant and the correct one is pulled on demand here.
//
// Safety: the archive is SHA256-verified FAIL-CLOSED before extraction (parallel to
// ProvisionGGUF's gate on the GGUF); extraction goes through the hardened
// update.Extractor (traversal/symlink safe) into a staging dir alongside the target
// (same filesystem, so promotion is an atomic rename); and bin-gpu is replaced only
// after llama-server is confirmed present in the staged output. A failed, tampered,
// or truncated fetch never leaves a half-populated or unverified bin-gpu.
func ProvisionGPUBinary(ctx context.Context, cfg *core.Config, client *http.Client, onStatus func(string)) (bool, error) {
	asset, ok := resolveGPUBinaryAsset()
	if !ok {
		return false, nil
	}
	return provisionGPUBinaryInto(ctx, ChatSidecarGPUBinaryDir(cfg), asset, client, onStatus)
}

// provisionGPUBinaryInto is the platform-independent core of ProvisionGPUBinary:
// fetch+verify+extract the given asset into binDir. Split out so the download/verify/
// extract/promote flow is testable with a crafted archive on any OS, without the
// platform asset-resolution gate (which yields nothing on macOS).
func provisionGPUBinaryInto(ctx context.Context, binDir string, asset gpuBinaryAsset, client *http.Client, onStatus func(string)) (bool, error) {
	server := gpuServerBinaryName()
	if _, err := os.Stat(filepath.Join(binDir, server)); err == nil {
		return false, nil // already deployed
	}

	// Stage inside the target's parent so the final promotion is a same-filesystem
	// rename (atomic), never a cross-device copy from the system temp dir.
	parent := filepath.Dir(binDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return false, fmt.Errorf("prepare GPU binary dir: %w", err)
	}
	work, err := os.MkdirTemp(parent, ".gpu-provision-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.RemoveAll(work) }()

	emitStatus(onStatus, "downloading GPU binary "+asset.name)
	archivePath := filepath.Join(work, asset.name)
	if err := downloadAndVerify(ctx, client, llamaCppReleaseBaseURL+"/"+asset.name, asset.sha256, archivePath); err != nil {
		return false, err
	}

	stage := filepath.Join(work, "stage")
	ext := update.Extractor{Kind: "GPU chat-host binary", Mode: gpuBinaryFileMode}
	if strings.HasSuffix(asset.name, ".zip") {
		err = ext.Zip(archivePath, stage)
	} else {
		err = ext.TarGz(archivePath, stage)
	}
	if err != nil {
		return false, fmt.Errorf("extract GPU binary %s: %w", asset.name, err)
	}

	// The macOS/Linux tarballs nest under llama-<tag>/; the Windows zip extracts flat.
	srcDir := stage
	if nested := filepath.Join(stage, "llama-"+LlamaCppReleaseTag); isDir(nested) {
		srcDir = nested
	}
	if _, err := os.Stat(filepath.Join(srcDir, server)); err != nil {
		return false, fmt.Errorf("GPU binary archive %s did not contain %s", asset.name, server)
	}

	// Replace any partial bin-gpu, then promote the verified staged dir atomically.
	_ = os.RemoveAll(binDir)
	if err := os.Rename(srcDir, binDir); err != nil {
		return false, fmt.Errorf("install GPU binary into %s: %w", binDir, err)
	}
	emitStatus(onStatus, "GPU binary deployed to "+binDir)
	return true, nil
}

// downloadAndVerify streams url to destPath, hashing as it goes, and fails closed
// if the SHA256 does not match want (deleting the partial file on any failure).
func downloadAndVerify(ctx context.Context, client *http.Client, url, want, destPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch %s: status %d", url, resp.StatusCode)
	}
	f, err := os.Create(destPath)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, hasher), resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(destPath)
		return fmt.Errorf("download %s: %w", url, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(destPath)
		return fmt.Errorf("flush %s: %w", destPath, closeErr)
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); got != want {
		_ = os.Remove(destPath)
		return fmt.Errorf("GPU binary %s SHA256 mismatch: got %s, want %s", filepath.Base(url), got, want)
	}
	return nil
}

// gpuBinaryFileMode makes the server binary and shared libraries executable and
// everything else 0644, independent of the install host's umask.
func gpuBinaryFileMode(name string) fs.FileMode {
	base := filepath.Base(name)
	switch {
	case base == "llama-server" || base == "llama-server.exe":
		return 0o755
	case strings.Contains(base, ".so"), strings.HasSuffix(base, ".dll"), strings.HasSuffix(base, ".dylib"):
		return 0o755
	default:
		return 0o644
	}
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
