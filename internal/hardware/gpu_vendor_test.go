package hardware

import (
	"os"
	"path/filepath"
	"testing"
)

// #13 broad-GPU: Linux vendor detection must read PCI vendor IDs from the DRM sysfs tree and
// prefer a discrete NVIDIA/AMD card over an Intel iGPU, so the daemon fetches the fastest
// vendor-native backend the host can run. Uses a fixture sysfs so the unit test never depends on
// the real machine's hardware.
func TestDetectGPUVendorLinux_PCIVendorIDs(t *testing.T) {
	cases := []struct {
		name    string
		vendors map[string]string // cardN -> "0x<id>"
		want    GPUVendor
	}{
		{"nvidia discrete", map[string]string{"card0": "0x10de"}, GPUVendorNVIDIA},
		{"amd discrete", map[string]string{"card0": "0x1002"}, GPUVendorAMD},
		{"intel igpu", map[string]string{"card0": "0x8086"}, GPUVendorIntel},
		{"nvidia wins over intel igpu", map[string]string{"card0": "0x8086", "card1": "0x10de"}, GPUVendorNVIDIA},
		{"amd wins over intel igpu", map[string]string{"card0": "0x8086", "card1": "0x1002"}, GPUVendorAMD},
		{"unknown vendor", map[string]string{"card0": "0x1234"}, GPUVendorUnknown},
		{"no gpu", map[string]string{}, GPUVendorUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for card, vendor := range tc.vendors {
				dir := filepath.Join(root, card, "device")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "vendor"), []byte(vendor+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got := detectGPUVendorLinux(filepath.Join(root, "card*", "device", "vendor"))
			if got != tc.want {
				t.Errorf("detectGPUVendorLinux = %q, want %q", got, tc.want)
			}
		})
	}
}

// Windows vendor detection keys on the runtime loader DLL — its presence is what makes the
// vendor-native binary loadable, which is exactly what should gate the fetch.
func TestDetectGPUVendorWindows_LoaderDLL(t *testing.T) {
	cases := []struct {
		dll  string
		want GPUVendor
	}{
		{"nvcuda.dll", GPUVendorNVIDIA},
		{"amdhip64.dll", GPUVendorAMD},
		{"ze_loader.dll", GPUVendorIntel},
		{"", GPUVendorUnknown},
	}
	for _, tc := range cases {
		dir := t.TempDir()
		if tc.dll != "" {
			if err := os.WriteFile(filepath.Join(dir, tc.dll), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got := detectGPUVendorWindows(dir); got != tc.want {
			t.Errorf("detectGPUVendorWindows(%q) = %q, want %q", tc.dll, got, tc.want)
		}
	}
}

// #13 broad-GPU: the backend policy must pick the detected vendor's native backend WHEN the
// release ships it for the platform, else the cross-vendor Vulkan fallback — and report none on a
// platform with no fetchable GPU binary. This is the "pull only the correct module" decision.
func TestPreferredGPUBackend_Policy(t *testing.T) {
	cases := []struct {
		goos, goarch string
		vendor       GPUVendor
		want         string
		ok           bool
	}{
		{"windows", "amd64", GPUVendorNVIDIA, "cuda", true}, // native available
		{"windows", "amd64", GPUVendorAMD, "rocm", true},
		{"windows", "amd64", GPUVendorIntel, "sycl", true},
		{"linux", "amd64", GPUVendorAMD, "vulkan", true}, // no Linux ROCm in b13603 -> Vulkan fallback
		{"linux", "amd64", GPUVendorIntel, "sycl", true},
		{"linux", "amd64", GPUVendorNVIDIA, "cuda", true}, // Linux CUDA shipped in b13603
		{"linux", "amd64", GPUVendorUnknown, "vulkan", true},
		{"linux", "arm64", GPUVendorNVIDIA, "vulkan", true}, // only Vulkan on arm64
		{"darwin", "arm64", GPUVendorUnknown, "", false},    // Metal in CPU binary; nothing to fetch
	}
	for _, tc := range cases {
		got, ok := preferredGPUBackend(tc.goos, tc.goarch, tc.vendor)
		if ok != tc.ok || string(got) != tc.want {
			t.Errorf("preferredGPUBackend(%s/%s, %s) = (%q, %v), want (%q, %v)", tc.goos, tc.goarch, tc.vendor, got, ok, tc.want, tc.ok)
		}
	}
}
