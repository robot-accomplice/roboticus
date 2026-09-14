package hardware

import "testing"

// TestParseNvidiaSMIMemory covers the nvidia-smi memory-row parse without an NVIDIA GPU present, so
// the VRAM-fit path has deterministic coverage of the one place a probe can misread a real number.
func TestParseNvidiaSMIMemory(t *testing.T) {
	got := parseNvidiaSMIMemory("8192, 7500\n")
	if !got.Ok || got.TotalBytes != uint64(8192)<<20 || got.FreeBytes != uint64(7500)<<20 {
		t.Errorf("wrong parse: %+v", got)
	}
	// Multi-GPU output: the first row wins.
	if g := parseNvidiaSMIMemory("16384, 16000\n8192, 7500\n"); g.TotalBytes != uint64(16384)<<20 {
		t.Errorf("first GPU row should win, got %+v", g)
	}
	// Malformed / non-numeric -> Ok=false, no panic.
	if g := parseNvidiaSMIMemory("garbage output"); g.Ok {
		t.Errorf("malformed output must yield Ok=false, got %+v", g)
	}
	// Empty -> Ok=false.
	if g := parseNvidiaSMIMemory(""); g.Ok {
		t.Errorf("empty output must yield Ok=false, got %+v", g)
	}
}
