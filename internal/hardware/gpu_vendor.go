package hardware

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"roboticus/internal/llm"
)

// GPUVendor is the GPU silicon vendor detected on the host. It drives vendor-native backend
// selection (CUDA for NVIDIA, ROCm/HIP for AMD, SYCL for Intel); Vulkan is the cross-vendor
// fallback and needs no vendor identification, so "unknown"/"none" simply route to Vulkan.
type GPUVendor string

const (
	GPUVendorNVIDIA  GPUVendor = "nvidia"
	GPUVendorAMD     GPUVendor = "amd"
	GPUVendorIntel   GPUVendor = "intel"
	GPUVendorUnknown GPUVendor = "unknown" // a GPU/host we can't attribute — use the Vulkan fallback
)

// PCI vendor IDs as reported in Linux sysfs (/sys/.../device/vendor is "0x<id>\n").
const (
	pciVendorNVIDIA = "0x10de"
	pciVendorAMD    = "0x1002"
	pciVendorIntel  = "0x8086"
)

// drmVendorGlob points at the Linux DRM PCI-vendor files. A package var so a test can point it at
// a fixture tree instead of the real /sys.
var drmVendorGlob = "/sys/class/drm/card*/device/vendor"

// windowsSystemDir is where Windows GPU-runtime loader DLLs live. A package var for test injection.
var windowsSystemDir = defaultWindowsSystemDir()

func defaultWindowsSystemDir() string {
	if root := os.Getenv("SystemRoot"); root != "" {
		return filepath.Join(root, "System32")
	}
	return `C:\Windows\System32`
}

// DetectGPUVendor probes the host for its GPU vendor. On Linux it reads PCI vendor IDs from
// sysfs; on Windows it checks for the vendor runtime loader DLLs (the presence of the runtime is
// what makes a vendor-native binary actually loadable). Anything else — macOS (Metal), an
// unreadable probe, no discrete GPU — returns Unknown, which routes to the cross-vendor Vulkan
// backend. Detection is intentionally OPTIMISTIC: a wrong guess is caught at runtime by the chat
// host's generation probe, which falls back to Vulkan then CPU, so mis-detection degrades, never breaks.
func DetectGPUVendor() GPUVendor {
	switch runtime.GOOS {
	case "linux":
		return detectGPUVendorLinux(drmVendorGlob)
	case "windows":
		return detectGPUVendorWindows(windowsSystemDir)
	default:
		return GPUVendorUnknown
	}
}

// detectGPUVendorLinux reads every DRM device's PCI vendor id and returns the highest-preference
// vendor present (NVIDIA > AMD > Intel), so a discrete NVIDIA/AMD card wins over an Intel iGPU.
func detectGPUVendorLinux(glob string) GPUVendor {
	matches, err := filepath.Glob(glob)
	if err != nil {
		return GPUVendorUnknown
	}
	var sawAMD, sawIntel bool
	for _, path := range matches {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(string(raw)) {
		case pciVendorNVIDIA:
			return GPUVendorNVIDIA // discrete NVIDIA wins outright
		case pciVendorAMD:
			sawAMD = true
		case pciVendorIntel:
			sawIntel = true
		}
	}
	switch {
	case sawAMD:
		return GPUVendorAMD
	case sawIntel:
		return GPUVendorIntel
	default:
		return GPUVendorUnknown
	}
}

// PreferredGPUBackend picks the GPU backend to provision for THIS host: the detected vendor's
// native backend when the b9632 release ships it for this platform (faster), else the cross-vendor
// Vulkan fallback. ok=false means the platform has no fetchable GPU binary at all (macOS uses
// Metal in the CPU binary; CPU-only elsewhere). This is the "pull only the correct module"
// decision — the caller provisions exactly the returned backend.
func PreferredGPUBackend() (llm.GPUBackendID, bool) {
	return preferredGPUBackend(runtime.GOOS, runtime.GOARCH, DetectGPUVendor())
}

// preferredGPUBackend is PreferredGPUBackend with platform+vendor injected for testing.
func preferredGPUBackend(goos, goarch string, vendor GPUVendor) (llm.GPUBackendID, bool) {
	avail := llm.AvailableGPUBackends(goos, goarch)
	if len(avail) == 0 {
		return "", false
	}
	if native, ok := vendorNativeBackend(vendor); ok {
		for _, b := range avail {
			if b == native {
				return native, true
			}
		}
	}
	// Vulkan is always last in avail — the cross-vendor fallback when no native match.
	return avail[len(avail)-1], true
}

// vendorNativeBackend maps a detected vendor to its fastest llama.cpp backend.
func vendorNativeBackend(v GPUVendor) (llm.GPUBackendID, bool) {
	switch v {
	case GPUVendorNVIDIA:
		return llm.GPUBackendIDCUDA, true
	case GPUVendorAMD:
		return llm.GPUBackendIDROCm, true
	case GPUVendorIntel:
		return llm.GPUBackendIDSYCL, true
	default:
		return "", false
	}
}

// detectGPUVendorWindows keys on the vendor runtime loader DLL: nvcuda (NVIDIA CUDA driver),
// amdhip64 (AMD HIP), or ze_loader (Intel Level Zero / oneAPI). The loader's presence is the
// signal that the vendor-native llama-server can actually load, which is exactly what we want to
// gate the fetch on. NVIDIA wins when multiple are present (discrete-first).
func detectGPUVendorWindows(systemDir string) GPUVendor {
	exists := func(dll string) bool {
		_, err := os.Stat(filepath.Join(systemDir, dll))
		return err == nil
	}
	switch {
	case exists("nvcuda.dll"):
		return GPUVendorNVIDIA
	case exists("amdhip64.dll"):
		return GPUVendorAMD
	case exists("ze_loader.dll"):
		return GPUVendorIntel
	default:
		return GPUVendorUnknown
	}
}
