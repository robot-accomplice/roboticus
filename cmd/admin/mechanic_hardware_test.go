package admin

import (
	"strings"
	"testing"

	"roboticus/internal/hardware"
)

// The mechanic GPU line must be HONEST: Metal is confirmed; Vulkan is conditional on a
// compatible GPU being present (the runtime probe confirms it), and an un-provisioned
// binary says so — it must never render a bare "GPU present" promise from a static
// assessment. This is the same no-over-promise contract the install copy holds.
func TestMechanicGPUDetail_Honest(t *testing.T) {
	if d := mechanicGPUDetail(hardware.Assessment{GPU: hardware.GPUBackendMetal}); !strings.Contains(d, "Metal") {
		t.Errorf("Metal detail must mention Metal: %q", d)
	}
	bundled := mechanicGPUDetail(hardware.Assessment{GPU: hardware.GPUBackendVulkan, GPUBinaryBundled: true})
	if !strings.Contains(bundled, "if a compatible GPU is present") {
		t.Errorf("bundled Vulkan must be conditional, not a promise: %q", bundled)
	}
	notYet := mechanicGPUDetail(hardware.Assessment{GPU: hardware.GPUBackendVulkan, GPUBinaryBundled: false})
	if !strings.Contains(notYet, "not provisioned yet") {
		t.Errorf("un-provisioned Vulkan must say the binary isn't present yet: %q", notYet)
	}
	if d := mechanicGPUDetail(hardware.Assessment{GPU: hardware.GPUBackendCPU}); !strings.Contains(d, "CPU") {
		t.Errorf("CPU detail must mention CPU: %q", d)
	}
}
