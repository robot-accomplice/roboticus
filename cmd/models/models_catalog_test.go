package models

import "testing"

// ggufFitsRAM is the advisory hardware-fit behind `models catalog files --fits`. It
// must claim a fit ONLY with real headroom (weights + KV cache + OS), and must never
// claim a fit it cannot substantiate (unknown size or RAM) — an over-optimistic "fits"
// leads an operator to install a model that then OOM-kills the sidecar.
func TestGGUFFitsRAM(t *testing.T) {
	const gib = 1 << 30
	cases := []struct {
		name     string
		fileSize int64
		ramBytes uint64
		want     bool
	}{
		{"small model on big host fits", 4 * gib, 32 * gib, true},
		{"model needing exactly the headroom fits", 10 * gib, 13 * gib, true}, // 13 >= 10*1.3
		{"model just over the headroom does not fit", 10 * gib, 12 * gib, false},
		{"huge model on small host does not fit", 51 * gib, 16 * gib, false},
		{"unknown size never fits", 0, 32 * gib, false},
		{"unknown RAM never fits", 4 * gib, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ggufFitsRAM(tc.fileSize, tc.ramBytes); got != tc.want {
				t.Errorf("ggufFitsRAM(%d, %d) = %v, want %v", tc.fileSize, tc.ramBytes, got, tc.want)
			}
		})
	}
}
