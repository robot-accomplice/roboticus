package llm

import "testing"

// TestChatModelCatalog_WellFormed pins the catalog invariants the hardware-aware
// suggestion depends on: NON-DECREASING RAM order (SelectChatModel relies on it), and
// every entry being a real, fully-specified pin (commit-SHA revision + 64-hex
// content SHA256 + positive size). A malformed or mis-ordered entry would either
// suggest a model the machine cannot run or turn install into a dead route.
//
// Order is non-decreasing rather than strictly ascending because a MoE shares a dense
// model's RAM fit-tier: the qwen3-30b-a3b MoE and the qwen2.5-14b both need a 32GiB-class
// box to fit, but the MoE runs far faster (fewer active params). They are distinguished by
// the backend-aware pick (eligibleForBackend), not by the RAM tier, so they legitimately
// occupy the same MinRAMBytes.
func TestChatModelCatalog_WellFormed(t *testing.T) {
	if len(chatModelCatalog) == 0 {
		t.Fatal("catalog must not be empty")
	}
	var prev uint64
	for i, m := range chatModelCatalog {
		if i > 0 && m.MinRAMBytes < prev {
			t.Errorf("catalog[%d] %q MinRAMBytes %d not non-decreasing (prev %d)", i, m.Label, m.MinRAMBytes, prev)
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
	// SelectChatModel is dense-only (a MoE is auto-selected only through the backend-aware pick),
	// so the largest model it can return is the largest DENSE entry, not chatModelCatalog's last.
	dense := denseChatModels()
	floor := dense[0]
	top := dense[len(dense)-1]

	cases := []struct {
		name     string
		ramBytes uint64
		wantSHA  string
	}{
		{"detection failed (0) -> floor", 0, floor.GGUF.SHA256},
		{"below floor threshold -> floor", 2 * GiB, floor.GGUF.SHA256},
		{"huge RAM -> top", 256 * GiB, top.GGUF.SHA256},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectChatModel(tc.ramBytes).GGUF.SHA256; got != tc.wantSHA {
				t.Fatalf("SelectChatModel(%d) = %s, want %s", tc.ramBytes, got, tc.wantSHA)
			}
		})
	}

	// AT EXACTLY THE FLOOR'S TIER the pick is not necessarily the floor itself, and must not be
	// asserted to be: the tier list is non-decreasing, so another entry may share the floor's tier
	// (the 3B floor and phi-3.5-mini both declare 8GiB), and where two entries fit, the larger is
	// the right answer. The properties that must hold are the two the tier system exists for.
	atFloorTier := SelectChatModel(floor.MinRAMBytes)
	if atFloorTier.MinRAMBytes > floor.MinRAMBytes {
		t.Fatalf("SelectChatModel(%d) chose %q needing %d RAM (over budget at the floor's own tier)",
			floor.MinRAMBytes, atFloorTier.Label, atFloorTier.MinRAMBytes)
	}
	if atFloorTier.GGUF.Size < floor.GGUF.Size {
		t.Fatalf("SelectChatModel(%d) chose %q, smaller than the floor it already fits", floor.MinRAMBytes, atFloorTier.Label)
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

// TestReconcileChatSpecWithCatalog is the RCA fix for the functional-gate provisioning failure: a 14B pinned in
// config with a leftover 7B `size` false-failed the download's size check. The framework OWNS the
// byte-facts of a model it ships, so a config that names a catalog model (repo+file) gets the
// catalog's authoritative size/sha/revision, not a drift-prone hand-maintained copy.
func TestReconcileChatSpecWithCatalog(t *testing.T) {
	want14b, ok := CatalogGGUFByRepoFile("bartowski/Qwen2.5-14B-Instruct-GGUF", "Qwen2.5-14B-Instruct-Q4_K_M.gguf")
	if !ok {
		t.Fatal("14B must be a shipped catalog model")
	}

	// The exact RCA: 14B pinned, but size is the 7B's leftover value. Catalog size wins.
	drifted := GGUFSpec{
		Repo: "bartowski/Qwen2.5-14B-Instruct-GGUF",
		File: "Qwen2.5-14B-Instruct-Q4_K_M.gguf",
		Size: 4683074240, // the 7B's size, wrong for the 14B
	}
	got := reconcileChatSpecWithCatalog(drifted)
	if got.Size != want14b.Size {
		t.Errorf("drifted size not reconciled: got %d, want catalog %d", got.Size, want14b.Size)
	}
	if got.SHA256 != want14b.SHA256 || got.Revision != want14b.Revision {
		t.Errorf("sha/revision not sourced from catalog: got sha=%s rev=%s", got.SHA256, got.Revision)
	}

	// A genuinely custom pin (repo the framework does not ship) is left fully operator-owned.
	custom := GGUFSpec{Repo: "someone/Custom-Model-GGUF", File: "custom.gguf", Size: 123, SHA256: "deadbeef"}
	if out := reconcileChatSpecWithCatalog(custom); out.Size != 123 || out.SHA256 != "deadbeef" {
		t.Errorf("custom pin must be untouched; got %+v", out)
	}

	// A URL-addressed spec is left alone (its bytes come from the URL, governed by the config SHA).
	urlSpec := GGUFSpec{Repo: "bartowski/Qwen2.5-14B-Instruct-GGUF", File: "Qwen2.5-14B-Instruct-Q4_K_M.gguf", URL: "https://example/x.gguf", Size: 7}
	if out := reconcileChatSpecWithCatalog(urlSpec); out.Size != 7 {
		t.Errorf("URL-addressed spec must be untouched; got size %d", out.Size)
	}
}
