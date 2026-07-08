package hardware

import "testing"

// The throughput fraction that makes the auto-pick speed-aware: discrete CUDA/ROCm run large
// models fast (1.0); Metal/Vulkan-integrated are prefill-bound at larger sizes (0.5); CPU is
// slowest (0.2, floor-leaning). Pins the cross-platform measurement.
func TestBackendThroughputFraction(t *testing.T) {
	cases := []struct {
		backend GPUBackend
		vendor  GPUVendor
		want    float64
	}{
		{GPUBackendVulkan, GPUVendorNVIDIA, 1.0}, // RTX 3080: 7B ~5-9s/turn
		{GPUBackendVulkan, GPUVendorAMD, 1.0},    // discrete ROCm
		{GPUBackendMetal, GPUVendorUnknown, 0.5}, // M4-base: 7B ~50s, Phi ~22s
		{GPUBackendVulkan, GPUVendorIntel, 0.5},  // integrated / uncertain -> conservative
		{GPUBackendVulkan, GPUVendorUnknown, 0.5},
		{GPUBackendCPU, GPUVendorUnknown, 0.2},
	}
	for _, c := range cases {
		if got := BackendThroughputFraction(c.backend, c.vendor); got != c.want {
			t.Errorf("BackendThroughputFraction(%s,%s) = %v, want %v", c.backend, c.vendor, got, c.want)
		}
	}
}
