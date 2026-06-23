package llm

import "testing"

// The bundled chat host's parallel slot count must be memory-aware: a constrained or
// detection-failed host keeps a single slot (the original memory-bounded default, no
// KV-cache regression), roomier hosts get more slots, and the count is capped so a
// big-RAM host running a big model still cannot multiply KV cache without bound.
func TestChatParallelSlotsForRAM(t *testing.T) {
	cases := []struct {
		name string
		ram  uint64
		want int
	}{
		{"detection failed -> floor 1", 0, 1},
		{"4GiB constrained -> 1", 4 * GiB, 1},
		{"just under 8GiB -> 1", 8*GiB - 1, 1},
		{"8GiB -> 2", 8 * GiB, 2},
		{"16GiB -> 2", 16 * GiB, 2},
		{"just under 32GiB -> 2", 32*GiB - 1, 2},
		{"32GiB -> 3", 32 * GiB, 3},
		{"128GiB -> 3 (capped)", 128 * GiB, 3},
	}
	for _, c := range cases {
		if got := chatParallelSlotsForRAM(c.ram); got != c.want {
			t.Errorf("%s: chatParallelSlotsForRAM(%d) = %d, want %d", c.name, c.ram, got, c.want)
		}
	}
}
