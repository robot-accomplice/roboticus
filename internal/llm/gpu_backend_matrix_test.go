package llm

import "testing"

// #13 broad-GPU: the backend-keyed asset table must return the RIGHT vendor-native archive per
// platform and reject backends the release doesn't publish (so the daemon falls back to Vulkan).
// Encodes the b13603 reality: Linux CUDA and Windows CUDA are two assets (server + cudart);
// no Linux ROCm in b13603 (falls back to Vulkan); arm64 and macOS have no vendor-native path.
func TestGPUBinaryAssetsForPlatform_Matrix(t *testing.T) {
	has := func(goos, goarch string, b GPUBackendID, wantAssets int) {
		t.Helper()
		assets, ok := gpuBinaryAssetsForPlatform(goos, goarch, b)
		if !ok || len(assets) != wantAssets {
			t.Errorf("%s/%s %s: ok=%v assets=%d, want ok=true assets=%d", goos, goarch, b, ok, len(assets), wantAssets)
		}
		for _, a := range assets {
			if len(a.sha256) != 64 {
				t.Errorf("%s/%s %s: asset %q has non-64-hex sha %q", goos, goarch, b, a.name, a.sha256)
			}
		}
	}
	absent := func(goos, goarch string, b GPUBackendID) {
		t.Helper()
		if _, ok := gpuBinaryAssetsForPlatform(goos, goarch, b); ok {
			t.Errorf("%s/%s %s: expected NO asset (should fall back to Vulkan)", goos, goarch, b)
		}
	}

	has("linux", "amd64", GPUBackendIDVulkan, 1)
	has("linux", "amd64", GPUBackendIDCUDA, 2) // server + cudart runtime
	has("linux", "amd64", GPUBackendIDSYCL, 1)
	absent("linux", "amd64", GPUBackendIDROCm) // no Linux ROCm in b13603 (falls back to Vulkan)

	has("windows", "amd64", GPUBackendIDVulkan, 1)
	has("windows", "amd64", GPUBackendIDCUDA, 2) // server + cudart runtime
	has("windows", "amd64", GPUBackendIDROCm, 1)
	has("windows", "amd64", GPUBackendIDSYCL, 1)

	has("linux", "arm64", GPUBackendIDVulkan, 1)
	absent("linux", "arm64", GPUBackendIDCUDA)

	// macOS uses Metal in the CPU binary — no fetchable GPU asset at all.
	absent("darwin", "arm64", GPUBackendIDVulkan)

	// gpuBackendsForPlatform lists available backends, Vulkan LAST (cross-vendor fallback).
	linuxBackends := gpuBackendsForPlatform("linux", "amd64")
	if len(linuxBackends) == 0 || linuxBackends[len(linuxBackends)-1] != GPUBackendIDVulkan {
		t.Errorf("linux/amd64 backends must end with Vulkan (fallback last), got %v", linuxBackends)
	}
	if len(gpuBackendsForPlatform("darwin", "arm64")) != 0 {
		t.Error("darwin must have no fetchable GPU backends")
	}
}
