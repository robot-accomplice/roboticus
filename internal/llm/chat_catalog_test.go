package llm

import "testing"

// TestChatModelCatalog_WellFormed pins the catalog invariants the hardware-aware
// suggestion depends on: ascending RAM order (SelectChatModel relies on it), and
// every entry being a real, fully-specified pin (commit-SHA revision + 64-hex
// content SHA256 + positive size). A malformed or mis-ordered entry would either
// suggest a model the machine cannot run or turn install into a dead route.
func TestChatModelCatalog_WellFormed(t *testing.T) {
	if len(chatModelCatalog) == 0 {
		t.Fatal("catalog must not be empty")
	}
	var prev uint64
	for i, m := range chatModelCatalog {
		if i > 0 && m.MinRAMBytes <= prev {
			t.Errorf("catalog[%d] %q MinRAMBytes %d not strictly ascending (prev %d)", i, m.Label, m.MinRAMBytes, prev)
		}
		prev = m.MinRAMBytes
		if m.Label == "" {
			t.Errorf("catalog[%d] missing label", i)
		}
		if !m.GGUF.IsConfigured() {
			t.Errorf("catalog[%d] %q is not a configured pin: %+v", i, m.Label, m.GGUF)
		}
		if len(m.GGUF.Revision) != 40 || !isLowerHex(m.GGUF.Revision) {
			t.Errorf("catalog[%d] %q revision must be a 40-char commit SHA, got %q", i, m.Label, m.GGUF.Revision)
		}
		if len(m.GGUF.SHA256) != 64 || !isLowerHex(m.GGUF.SHA256) {
			t.Errorf("catalog[%d] %q sha256 must be 64-char hex, got %q", i, m.Label, m.GGUF.SHA256)
		}
		if m.GGUF.Size <= 0 {
			t.Errorf("catalog[%d] %q size must be positive, got %d", i, m.Label, m.GGUF.Size)
		}
	}
}

// TestBundledChatGGUF_IsFloor pins that the package fallback default IS the catalog
// floor (the smallest, most-widely-runnable model), so a manual enable-without-GGUF
// gets something that runs on minimal hardware.
func TestBundledChatGGUF_IsFloor(t *testing.T) {
	if BundledChatGGUF.SHA256 != chatModelCatalog[0].GGUF.SHA256 {
		t.Fatalf("BundledChatGGUF must be the catalog floor, got %+v", BundledChatGGUF)
	}
}

// TestSelectChatModel pins the hardware-aware selection: pick the largest model that
// fits, never exceed RAM, and always return a usable floor when RAM is tiny or
// undetected.
func TestSelectChatModel(t *testing.T) {
	floor := chatModelCatalog[0]
	top := chatModelCatalog[len(chatModelCatalog)-1]

	cases := []struct {
		name     string
		ramBytes uint64
		wantSHA  string
	}{
		{"detection failed (0) -> floor", 0, floor.GGUF.SHA256},
		{"below floor threshold -> floor", 2 * GiB, floor.GGUF.SHA256},
		{"exactly floor threshold -> floor", floor.MinRAMBytes, floor.GGUF.SHA256},
		{"huge RAM -> top", 256 * GiB, top.GGUF.SHA256},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectChatModel(tc.ramBytes).GGUF.SHA256; got != tc.wantSHA {
				t.Fatalf("SelectChatModel(%d) = %s, want %s", tc.ramBytes, got, tc.wantSHA)
			}
		})
	}

	// Never suggest a model whose tier the machine cannot meet: the chosen tier's
	// MinRAMBytes must be <= the available RAM whenever RAM meets at least the floor.
	for ram := floor.MinRAMBytes; ram <= top.MinRAMBytes+64*GiB; ram += 3 * GiB {
		choice := SelectChatModel(ram)
		if choice.MinRAMBytes > ram {
			t.Fatalf("SelectChatModel(%d) chose %q needing %d RAM (over budget)", ram, choice.Label, choice.MinRAMBytes)
		}
	}

	// Monotonic: more RAM never yields a smaller model.
	var prevSize int64
	for ram := uint64(0); ram <= 64*GiB; ram += 2 * GiB {
		size := SelectChatModel(ram).GGUF.Size
		if size < prevSize {
			t.Fatalf("SelectChatModel non-monotonic at %d GB: size %d < prev %d", ram/GiB, size, prevSize)
		}
		prevSize = size
	}
}
