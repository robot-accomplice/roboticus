package hardware

import (
	"bufio"
	"context"
	"os/exec"

	"roboticus/internal/core"
	"strconv"
	"strings"
	"time"
)

// vramProbeTimeout bounds the external VRAM probe so a wedged driver tool never stalls sidecar launch.
const vramProbeTimeout = 3 * time.Second

// GPUVRAM reports a discrete GPU's VRAM in bytes. Ok is false for hosts whose VRAM we cannot measure
// (unified-memory Metal, Intel, or a probe failure); the caller then keeps a full-offload default
// rather than guessing a partial-offload fit from an unknown budget.
type GPUVRAM struct {
	TotalBytes uint64
	FreeBytes  uint64
	Ok         bool
}

// DetectGPUVRAM probes a discrete GPU's total/free VRAM so the chat-host tuner can size a partial GPU
// offload that fits. NVIDIA is read via nvidia-smi (shipped with any CUDA driver, on both Windows and
// Linux); other vendors return Ok=false for now and the caller degrades to full offload. This is the
// enabling probe for "the framework owns the sidecar's optimal offload in conjunction with the
// model+hardware": without a VRAM figure the tuner cannot compute a fit and must fall back.
func DetectGPUVRAM() GPUVRAM {
	switch DetectGPUVendor() {
	case GPUVendorNVIDIA:
		return detectNVIDIAVRAM()
	default:
		return GPUVRAM{}
	}
}

func detectNVIDIAVRAM() GPUVRAM {
	ctx, cancel := context.WithTimeout(context.Background(), vramProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, core.ResolveSystemBinary("nvidia-smi"),
		"--query-gpu=memory.total,memory.free", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return GPUVRAM{}
	}
	return parseNvidiaSMIMemory(string(out))
}

// parseNvidiaSMIMemory parses the first GPU row of `nvidia-smi --query-gpu=memory.total,memory.free
// --format=csv,noheader,nounits` (values in MiB) into bytes. Split from the exec call so the parsing
// is unit-testable without an NVIDIA GPU present.
func parseNvidiaSMIMemory(out string) GPUVRAM {
	const mib = 1 << 20
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) != 2 {
			continue
		}
		total, err1 := strconv.ParseUint(strings.TrimSpace(parts[0]), 10, 64)
		free, err2 := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 64)
		if err1 != nil || err2 != nil || total == 0 {
			continue
		}
		return GPUVRAM{TotalBytes: total * mib, FreeBytes: free * mib, Ok: true}
	}
	return GPUVRAM{}
}
