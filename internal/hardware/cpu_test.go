package hardware

import (
	"runtime"
	"testing"
)

// sample /proc/cpuinfo for a 2-physical-core, 2-threads-per-core CPU: 4 logical
// processors, physical id 0, core ids 0,0,1,1 -> 2 physical cores.
const procCPUInfo2Core4Thread = `processor	: 0
physical id	: 0
core id		: 0
processor	: 1
physical id	: 0
core id		: 0
processor	: 2
physical id	: 0
core id		: 1
processor	: 3
physical id	: 0
core id		: 1
`

// Collapsing SMT siblings is the WHY: llama.cpp scales with physical cores, so a
// 4-logical/2-physical host must size on 2, and an untopologized cpuinfo must fall
// back (0) rather than over-count.
func TestParseLinuxPhysicalCores(t *testing.T) {
	if got := parseLinuxPhysicalCores(procCPUInfo2Core4Thread); got != 2 {
		t.Errorf("collapsing SMT siblings: got %d physical cores, want 2", got)
	}
	if got := parseLinuxPhysicalCores(""); got != 0 {
		t.Errorf("empty cpuinfo: got %d, want 0 (caller falls back)", got)
	}
	// No topology fields (some VMs/containers) -> 0 so the caller falls back.
	if got := parseLinuxPhysicalCores("processor\t: 0\nprocessor\t: 1\n"); got != 0 {
		t.Errorf("no physical/core id: got %d, want 0", got)
	}
}

func TestPhysicalCoresInvariant(t *testing.T) {
	got := PhysicalCores()
	if got < 1 || got > runtime.NumCPU() {
		t.Errorf("PhysicalCores()=%d must be in [1, NumCPU()=%d]", got, runtime.NumCPU())
	}
}

func TestUsableCPUsInvariant(t *testing.T) {
	if got := UsableCPUs(); got < 1 || got > runtime.NumCPU() {
		t.Errorf("UsableCPUs()=%d must be in [1, NumCPU()=%d]", got, runtime.NumCPU())
	}
}
