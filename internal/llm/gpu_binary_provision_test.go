package llm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// makeGPUTarGz builds a gzip tarball nesting the given files under llama-<tag>/,
// mirroring the real llama.cpp Linux asset layout, and returns its bytes + sha256.
func makeGPUTarGz(t *testing.T, files map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		full := "llama-" + LlamaCppReleaseTag + "/" + name
		if err := tw.WriteHeader(&tar.Header{Name: full, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

// provisionGPUBinaryInto must fetch, SHA256-verify, extract, and promote the GPU
// binary into bin-gpu, unwrapping the llama-<tag>/ nesting so llama-server lands at
// the dir root where the sidecar looks for it.
func TestProvisionGPUBinaryInto_DeploysVerifiedArchive(t *testing.T) {
	archive, sum := makeGPUTarGz(t, map[string]string{
		// Name the server binary per-platform: real llama.cpp Windows archives ship
		// llama-server.exe, and the provisioner verifies gpuServerBinaryName() is present.
		gpuServerBinaryName(): "#!/fake gpu server",
		"libllama.so":         "lib",
		"README.txt":          "notes",
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	old := llamaCppReleaseBaseURL
	llamaCppReleaseBaseURL = srv.URL
	defer func() { llamaCppReleaseBaseURL = old }()

	binDir := filepath.Join(t.TempDir(), "embedder", "bin-gpu")
	asset := gpuBinaryAsset{name: "llama-" + LlamaCppReleaseTag + "-bin-ubuntu-vulkan-x64.tar.gz", sha256: sum}

	provisioned, err := provisionGPUBinaryInto(context.Background(), binDir, GPUBackendIDVulkan, []gpuBinaryAsset{asset}, srv.Client(), nil)
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if !provisioned {
		t.Fatal("expected provisioned=true on first deploy")
	}
	server := filepath.Join(binDir, gpuServerBinaryName())
	if fi, err := os.Stat(server); err != nil {
		t.Fatalf("llama-server not deployed to bin-gpu root: %v", err)
	} else if runtime.GOOS != "windows" && fi.Mode().Perm()&0o100 == 0 {
		// Windows has no Unix executable bit; the 0755 chmod is a no-op there.
		t.Errorf("llama-server must be executable, got mode %v", fi.Mode())
	}

	// The backend marker is written alongside the binary so the daemon can publish the real
	// offload backend (and the mechanic can detect which backend is deployed).
	if raw, err := os.ReadFile(filepath.Join(binDir, gpuBackendMarkerName)); err != nil {
		t.Fatalf("backend marker not written: %v", err)
	} else if got := strings.TrimSpace(string(raw)); got != string(GPUBackendIDVulkan) {
		t.Errorf("backend marker = %q, want %q", got, GPUBackendIDVulkan)
	}

	// Idempotent: a second call is a no-op (already deployed).
	provisioned, err = provisionGPUBinaryInto(context.Background(), binDir, GPUBackendIDVulkan, []gpuBinaryAsset{asset}, srv.Client(), nil)
	if err != nil {
		t.Fatalf("second provision: %v", err)
	}
	if provisioned {
		t.Error("expected provisioned=false when binary already present")
	}
}

// A SHA256 mismatch (corrupt/truncated/tampered download) must fail closed and must
// NOT populate bin-gpu — the supply-chain gate for the fetched binary.
func TestProvisionGPUBinaryInto_RejectsHashMismatch(t *testing.T) {
	archive, _ := makeGPUTarGz(t, map[string]string{"llama-server": "real"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	old := llamaCppReleaseBaseURL
	llamaCppReleaseBaseURL = srv.URL
	defer func() { llamaCppReleaseBaseURL = old }()

	binDir := filepath.Join(t.TempDir(), "embedder", "bin-gpu")
	wrongPin := strings.Repeat("0", 64)
	asset := gpuBinaryAsset{name: "llama-" + LlamaCppReleaseTag + "-bin-ubuntu-vulkan-x64.tar.gz", sha256: wrongPin}

	provisioned, err := provisionGPUBinaryInto(context.Background(), binDir, GPUBackendIDVulkan, []gpuBinaryAsset{asset}, srv.Client(), nil)
	if err == nil {
		t.Fatal("expected a SHA256 mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Errorf("expected SHA256 mismatch error, got %v", err)
	}
	if provisioned {
		t.Error("must not report provisioned on a hash mismatch")
	}
	if _, statErr := os.Stat(filepath.Join(binDir, "llama-server")); statErr == nil {
		t.Error("bin-gpu must be empty after a rejected download (fail-closed)")
	}
}

// TestGPUBinaryPinsMatchReleaseWorkflow guards the DRY coupling: this provisioner
// and .github/workflows/release.yml both pin the same llama.cpp Vulkan assets, so
// the tag and each Vulkan SHA256 the Go resolver carries must appear verbatim in the
// workflow. A LLAMA_TAG bump or a re-pin in one place fails here until the other
// matches — no silent drift between the release bundle and the on-demand fetch.
func TestGPUBinaryPinsMatchReleaseWorkflow(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release workflow: %v", err)
	}
	workflow := string(raw)

	if !strings.Contains(workflow, `LLAMA_TAG="`+LlamaCppReleaseTag+`"`) {
		t.Fatalf("release.yml LLAMA_TAG does not match provisioner LlamaCppReleaseTag %q", LlamaCppReleaseTag)
	}

	// Every GPU asset the REAL resolver can return — across ALL backends (vulkan/cuda/rocm/sycl,
	// including the Windows CUDA cudart runtime archive) — must carry the identical pin in the
	// workflow (asset name and 64-hex on one line). No silent drift between the release bundle's
	// pin table and the on-demand fetch.
	for _, goosarch := range []string{"linux/amd64", "linux/arm64", "windows/amd64"} {
		parts := strings.SplitN(goosarch, "/", 2)
		for _, backend := range gpuBackendsForPlatform(parts[0], parts[1]) {
			assets, ok := gpuBinaryAssetsForPlatform(parts[0], parts[1], backend)
			if !ok {
				t.Fatalf("resolver returned no assets for %q %s", goosarch, backend)
			}
			for _, asset := range assets {
				// release.yml keys its pin table on the ${LLAMA_TAG}-templated name; the cudart
				// runtime asset carries no tag, so templating leaves it unchanged.
				templated := strings.Replace(asset.name, LlamaCppReleaseTag, "${LLAMA_TAG}", 1)
				idx := strings.Index(workflow, templated+")")
				if idx == -1 {
					t.Fatalf("release.yml has no pin entry for GPU asset %q (%s %s)", templated, goosarch, backend)
				}
				end := strings.IndexByte(workflow[idx:], '\n')
				if end == -1 {
					end = len(workflow) - idx
				}
				line := workflow[idx : idx+end]
				if !strings.Contains(line, `"`+asset.sha256+`"`) {
					t.Fatalf("release.yml pin for %q does not match provisioner SHA256 %q; line=%q", asset.name, asset.sha256, line)
				}
			}
		}
	}
}
