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
	"time"

	"roboticus/internal/archive"
	"roboticus/internal/core"
)

// NewGPUProvisionClient is the HTTP client for fetching GPU binaries: a bounded timeout and
// Proxy DISABLED. The SHA256 pin already makes a tampered body fail-closed before extraction, so
// disabling the proxy is defense-in-depth — a hostile HTTP(S)_PROXY can neither intercept nor
// downgrade the fetch. Shared by the daemon's async boot provisioner and `mechanic repair` so both
// fetch identically.
func NewGPUProvisionClient(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	return &http.Client{Timeout: timeout, Transport: tr}
}

// LlamaCppReleaseTag pins the llama.cpp release the GPU (Vulkan) chat-host binary
// is fetched from at install/repair time. It MUST stay in sync with LLAMA_TAG in
// .github/workflows/release.yml and the SHA256 pins below; the release workflow and
// this provisioner are two consumers of the same pinned assets, and
// TestGPUBinaryPinsMatchReleaseWorkflow fails the build if they drift.
const LlamaCppReleaseTag = "b13603"

// llamaCppReleaseBaseURL is the GitHub release download base. A package var (not a
// const) so a test can point it at an httptest server serving a crafted archive.
var llamaCppReleaseBaseURL = "https://github.com/ggml-org/llama.cpp/releases/download/" + LlamaCppReleaseTag

// gpuBinaryAsset is a fetchable GPU llama-server release archive for one platform:
// its file name and the SHA256 it is verified against before extraction.
type gpuBinaryAsset struct {
	name   string
	sha256 string
}

// GPUBackendID identifies a GPU offload backend for on-demand asset selection. The
// vendor-native backends (cuda/rocm/sycl) are faster than the cross-vendor Vulkan fallback on
// their vendor's hardware; Vulkan is the universal cross-vendor backend and the last-resort GPU
// choice before CPU. The daemon detects the host's GPU vendor, provisions ONLY the matching
// backend's binary (ship-light), and the existing runtime probe falls back to Vulkan then CPU if
// the vendor-native binary can't load (missing driver/runtime) — so a native backend is a
// proven-fallback optimization, never a breakage risk.
type GPUBackendID string

const (
	GPUBackendIDCUDA   GPUBackendID = "cuda"
	GPUBackendIDROCm   GPUBackendID = "rocm"
	GPUBackendIDSYCL   GPUBackendID = "sycl"
	GPUBackendIDVulkan GPUBackendID = "vulkan"
)

// resolveGPUBinaryAsset returns the cross-vendor GPU (Vulkan) llama-server archive for the
// running platform — the always-available GPU backend — or ok=false when there is no separate
// GPU binary to fetch (macOS uses Metal built into the CPU binary; other platforms are CPU-only).
func resolveGPUBinaryAsset() (gpuBinaryAsset, bool) {
	return gpuBinaryAssetForPlatform(runtime.GOOS, runtime.GOARCH)
}

// gpuBinaryAssetForPlatform is the Vulkan single-asset resolver kept for the always-available
// cross-vendor path (GPUBinaryProvisionable, the default provision). It delegates to the
// backend-keyed table so there is one source of pins.
func gpuBinaryAssetForPlatform(goos, goarch string) (gpuBinaryAsset, bool) {
	assets, ok := gpuBinaryAssetsForPlatform(goos, goarch, GPUBackendIDVulkan)
	if !ok || len(assets) == 0 {
		return gpuBinaryAsset{}, false
	}
	return assets[0], true
}

// gpuBinaryAssetsForPlatform returns the llama-server archive(s) to fetch for a (platform,
// backend) — SHA256-pinned to LlamaCppReleaseTag. Most backends are a single archive; CUDA
// also needs its separate CUDA runtime (cudart) archive extracted alongside it, so it returns
// two. ok=false means that backend has no prebuilt asset for the platform in this release
// (e.g. no Linux ROCm in b13603, no vendor-native on arm64/macOS) — the caller falls back to
// Vulkan. Pins are verbatim from the ggml-org/llama.cpp b13603 release digests; they MUST match
// .github/workflows/release.yml (TestGPUBinaryPinsMatchReleaseWorkflow guards the coupling).
func gpuBinaryAssetsForPlatform(goos, goarch string, backend GPUBackendID) ([]gpuBinaryAsset, bool) {
	tag := LlamaCppReleaseTag
	a := func(name, sha string) gpuBinaryAsset { return gpuBinaryAsset{"llama-" + tag + "-bin-" + name, sha} }
	switch goos + "/" + goarch {
	case "linux/amd64":
		switch backend {
		case GPUBackendIDVulkan:
			return []gpuBinaryAsset{a("ubuntu-vulkan-x64.tar.gz", "06a00889d3c78ba3420eb9923051837fb66951243c4786eff6c7991521511d7d")}, true
		case GPUBackendIDCUDA:
			return []gpuBinaryAsset{
				a("ubuntu-cuda-12.8-x64.tar.gz", "5d0b6fbadda08ef57338fc03775922fb560d9c5dff59cafeb8c157e709eb0827"),
				{"cudart-llama-" + tag + "-bin-ubuntu-cuda-12.8-x64.tar.gz", "9f80dac6f196780cc5eb58780275e250aabd0b6710108cd2e6f7af7201257f3b"},
			}, true
		case GPUBackendIDSYCL:
			return []gpuBinaryAsset{a("ubuntu-sycl-fp16-x64.tar.gz", "0f8f2e13ed971f468fa9ddba3679b5a7997164f01cc388d55342570b7ac6c19d")}, true
		}
	case "linux/arm64":
		if backend == GPUBackendIDVulkan {
			return []gpuBinaryAsset{a("ubuntu-vulkan-arm64.tar.gz", "22e6ce8e3e03c31a77fef9987885f400a1122e84293fc2b446a0cefe86db96e5")}, true
		}
	case "windows/amd64":
		switch backend {
		case GPUBackendIDVulkan:
			return []gpuBinaryAsset{a("win-vulkan-x64.zip", "a29d9bf366af4c9f0c4d712990ebe2f867567b616746e66c341cc75465271b70")}, true
		case GPUBackendIDCUDA:
			// CUDA needs the runtime libs (cudart64/cublas) alongside the server binary.
			return []gpuBinaryAsset{
				a("win-cuda-12.4-x64.zip", "a4233b55ba70efcdc54b57880601374696dca3e9b6cc47f040b7233011004139"),
				{"cudart-llama-bin-win-cuda-12.4-x64.zip", "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6"},
			}, true
		case GPUBackendIDROCm:
			return []gpuBinaryAsset{a("win-rocm-10.0-x64.zip", "a9e1a0c86aac0cef1af1cd528be65b8f00ad2c76699a6414d3f5c5efd723c261")}, true
		case GPUBackendIDSYCL:
			return []gpuBinaryAsset{a("win-sycl-x64.zip", "df17444186eee26311c6723a1e04b00acdeb324124bc18b5ac411050675b2395")}, true
		}
	}
	return nil, false
}

// AvailableGPUBackends lists the GPU backends with a fetchable asset for a platform, vendor-native
// first and Vulkan last. Exported so the daemon can intersect the detected vendor's preferred
// backend with what the release actually ships.
func AvailableGPUBackends(goos, goarch string) []GPUBackendID {
	return gpuBackendsForPlatform(goos, goarch)
}

// gpuBackendsForPlatform lists the GPU backends that HAVE a prebuilt asset for a platform, in
// vendor-native-first preference order (Vulkan always last as the cross-vendor fallback). The
// daemon intersects this with the DETECTED vendor to pick what to actually fetch.
func gpuBackendsForPlatform(goos, goarch string) []GPUBackendID {
	var out []GPUBackendID
	for _, b := range []GPUBackendID{GPUBackendIDCUDA, GPUBackendIDROCm, GPUBackendIDSYCL, GPUBackendIDVulkan} {
		if _, ok := gpuBinaryAssetsForPlatform(goos, goarch, b); ok {
			out = append(out, b)
		}
	}
	return out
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

// ProvisionGPUBinaryBackend fetches, verifies, and extracts the given backend's llama-server
// asset(s) into the instance's bin-gpu dir. Ship-light: only the ONE selected backend is fetched
// (never the whole matrix). Returns (false, nil) when the backend has no asset for this platform
// (macOS/CPU, or a vendor-native backend absent from the release) so the caller can fall back.
func ProvisionGPUBinaryBackend(ctx context.Context, cfg *core.Config, backend GPUBackendID, client *http.Client, onStatus func(string)) (bool, error) {
	assets, ok := gpuBinaryAssetsForPlatform(runtime.GOOS, runtime.GOARCH, backend)
	if !ok {
		return false, nil
	}
	binDir := ChatSidecarGPUBinaryDir(cfg)
	// Backend SWITCH: if a DIFFERENT backend is currently deployed (e.g. an upgraded install still
	// carries the old bundled Vulkan but this host prefers CUDA), clear bin-gpu so the preferred
	// backend replaces it — otherwise provisionGPUBinaryInto would no-op on the present binary.
	// Same backend or none deployed falls through to the normal deploy / already-present no-op.
	if deployed, present := DeployedGPUBackend(cfg); present && deployed != backend {
		_ = os.RemoveAll(binDir)
	}
	return provisionGPUBinaryInto(ctx, binDir, backend, assets, client, onStatus)
}

// gpuBackendMarkerName records, inside bin-gpu, which backend was provisioned, so the daemon can
// publish the ACTUAL offload backend (cuda/rocm/sycl/vulkan) instead of a hardcoded label (#28-style
// honesty) and the mechanic can detect a stale/failed backend to re-provision.
const gpuBackendMarkerName = ".backend"

// ReadGPUBackendMarker returns the backend recorded in the provisioned bin-gpu dir. ok=false when
// no GPU binary is provisioned or the marker is absent (a pre-marker install; the caller then
// treats it as the cross-vendor Vulkan default).
func ReadGPUBackendMarker(cfg *core.Config) (GPUBackendID, bool) {
	raw, err := os.ReadFile(filepath.Join(ChatSidecarGPUBinaryDir(cfg), gpuBackendMarkerName))
	if err != nil {
		return "", false
	}
	b := GPUBackendID(strings.TrimSpace(string(raw)))
	if b == "" {
		return "", false
	}
	return b, true
}

// gpuUnusableMarkerName records a backend that was fetched but FAILED to load/generate at runtime
// (missing driver/runtime or an incompatible binary), so the async boot provisioner does not
// re-fetch the same failing vendor-native backend every boot after it has been downgraded to
// Vulkan. Cleared by `mechanic repair` (an explicit operator re-check).
const gpuUnusableMarkerName = ".unusable-backend"

// MarkGPUBackendUnusable records that a backend failed at runtime (see gpuUnusableMarkerName).
func MarkGPUBackendUnusable(cfg *core.Config, backend GPUBackendID) {
	dir := ChatSidecarGPUBinaryDir(cfg)
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, gpuUnusableMarkerName), []byte(string(backend)+"\n"), 0o644)
}

// IsGPUBackendUnusable reports whether backend was recorded unusable on this host.
func IsGPUBackendUnusable(cfg *core.Config, backend GPUBackendID) bool {
	raw, err := os.ReadFile(filepath.Join(ChatSidecarGPUBinaryDir(cfg), gpuUnusableMarkerName))
	if err != nil {
		return false
	}
	return GPUBackendID(strings.TrimSpace(string(raw))) == backend
}

// ClearGPUBackendUnusable removes the unusable-backend record so a re-check (mechanic repair) can
// try the vendor-native backend again — e.g. after the operator installs the missing GPU driver.
func ClearGPUBackendUnusable(cfg *core.Config) {
	_ = os.Remove(filepath.Join(ChatSidecarGPUBinaryDir(cfg), gpuUnusableMarkerName))
}

// DeployedGPUBackend reports the GPU backend currently in bin-gpu: the recorded marker, or Vulkan
// for a legacy pre-marker binary (the only backend that was ever BUNDLED, before v1.3.9 made GPU
// binaries a-la-carte), or ok=false when no GPU binary is deployed. The provisioner and the
// mechanic key on this so an upgraded install still carrying bundled Vulkan is correctly seen as
// "Vulkan deployed" and replaced only when the host actually prefers a vendor-native backend.
func DeployedGPUBackend(cfg *core.Config) (GPUBackendID, bool) {
	if b, ok := ReadGPUBackendMarker(cfg); ok {
		return b, true
	}
	if ChatSidecarGPUBinaryPath(cfg) != "" {
		return GPUBackendIDVulkan, true
	}
	return "", false
}

// provisionGPUBinaryInto is the platform-independent core: fetch+verify+extract the backend's
// asset(s) into binDir. A backend is usually one archive; Windows CUDA is two (the server binary
// + the cudart runtime libs), extracted into the SAME staged dir so llama-server and its runtime
// DLLs land together. Split out so the download/verify/extract/promote flow is testable with a
// crafted archive on any OS, without the platform asset-resolution gate. Every archive is
// SHA256-verified FAIL-CLOSED before extraction; promotion is an atomic same-filesystem rename
// only after llama-server is confirmed present, so a failed/tampered fetch never leaves a
// half-populated bin-gpu.
func provisionGPUBinaryInto(ctx context.Context, binDir string, backend GPUBackendID, assets []gpuBinaryAsset, client *http.Client, onStatus func(string)) (bool, error) {
	if len(assets) == 0 {
		return false, nil
	}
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

	stage := filepath.Join(work, "stage")
	ext := archive.Extractor{Kind: "GPU chat-host binary", Mode: gpuBinaryFileMode}
	for _, asset := range assets {
		emitStatus(onStatus, "downloading GPU binary "+asset.name)
		archivePath := filepath.Join(work, asset.name)
		if err := downloadAndVerify(ctx, client, llamaCppReleaseBaseURL+"/"+asset.name, asset.sha256, archivePath); err != nil {
			return false, err
		}
		if strings.HasSuffix(asset.name, ".zip") {
			err = ext.Zip(archivePath, stage)
		} else {
			err = ext.TarGz(archivePath, stage)
		}
		if err != nil {
			return false, fmt.Errorf("extract GPU binary %s: %w", asset.name, err)
		}
	}

	// The macOS/Linux tarballs nest under llama-<tag>/; the Windows zips extract flat.
	// (Multi-asset today is Windows CUDA only — both zips flat — so the merged stage is srcDir.)
	srcDir := stage
	if nested := filepath.Join(stage, "llama-"+LlamaCppReleaseTag); isDir(nested) {
		srcDir = nested
	}
	if _, err := os.Stat(filepath.Join(srcDir, server)); err != nil {
		return false, fmt.Errorf("GPU binary archive(s) %v did not contain %s", assetNames(assets), server)
	}

	// Record which backend this is INSIDE the staged dir, so it promotes atomically with the
	// binary (the daemon reads it to publish the real offload backend; the mechanic reads it to
	// detect a stale/failed backend).
	if backend != "" {
		if err := os.WriteFile(filepath.Join(srcDir, gpuBackendMarkerName), []byte(string(backend)+"\n"), 0o644); err != nil {
			return false, fmt.Errorf("write GPU backend marker: %w", err)
		}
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

func assetNames(assets []gpuBinaryAsset) []string {
	names := make([]string, 0, len(assets))
	for _, a := range assets {
		names = append(names, a.name)
	}
	return names
}
