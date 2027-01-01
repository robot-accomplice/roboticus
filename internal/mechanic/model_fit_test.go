package mechanic

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/hostresources"
)

const gib = 1 << 30

// concludeModelFit downsizes only when the pinned model is larger than the MEASURED available
// RAM and a smaller catalog model fits; it never nags to upgrade and never fires when fitting.
func TestConcludeModelFit(t *testing.T) {
	// ~11.25GB footprint (a 14B-class model) on a box with ~6GB available -> downsize.
	rec := concludeModelFit(uint64(11.25*gib), "Qwen2.5 14B", 6*gib, false)
	if rec == nil || rec.ReasonCode != modelFitDownsizeReason {
		t.Fatalf("oversized model must recommend a downsize, got %+v", rec)
	}
	if rec.RecommendedID == "" || rec.Evidence == "" {
		t.Fatalf("recommendation must name a model + evidence, got %+v", rec)
	}

	// The same model on a box with ample available RAM -> no recommendation (fits; never nag up).
	if concludeModelFit(uint64(11.25*gib), "Qwen2.5 14B", 40*gib, false) != nil {
		t.Fatal("a fitting model must not be re-sized")
	}
	// Zero inputs are quiet.
	if concludeModelFit(0, "x", 6*gib, false) != nil || concludeModelFit(6*gib, "x", 0, false) != nil {
		t.Fatal("zero footprint/available must be a no-op")
	}
}

func TestMedianAvailableBytes(t *testing.T) {
	if medianAvailableBytes(nil) != 0 {
		t.Fatal("no samples -> 0")
	}
	// Fewer than the minimum samples -> 0 (not a trend).
	two := []hostresources.Snapshot{{MemoryAvailableBytes: 4 * gib}, {MemoryAvailableBytes: 5 * gib}}
	if medianAvailableBytes(two) != 0 {
		t.Fatal("below the sample floor -> 0")
	}
	five := []hostresources.Snapshot{
		{MemoryAvailableBytes: 3 * gib}, {MemoryAvailableBytes: 6 * gib}, {MemoryAvailableBytes: 5 * gib},
		{MemoryAvailableBytes: 4 * gib}, {MemoryAvailableBytes: 7 * gib},
	}
	if got := medianAvailableBytes(five); got != 5*gib {
		t.Fatalf("median = %d, want %d", got, 5*gib)
	}
}

// The model-fit domain reads measured available RAM from turn_diagnostics and proposes a switch
// when the pinned model is oversized for it — advisory (proposed, never applied).
func TestModelFitDomain(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "modelfit.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	cfg := core.DefaultConfig()
	// Pin a 14B-class model (~9GB file -> ~11.25GB footprint).
	cfg.Models.LocalChatHost.GGUF = core.GGUFSpecConfig{File: "Qwen2.5-14B-Instruct-Q4_K_M.gguf", Size: 9_000_000_000}
	dom := modelFitDomain{store: store, cfg: &cfg}

	seed := func(id string, availBytes uint64) {
		snap, _ := json.Marshal(hostresources.Snapshot{MemoryAvailableBytes: availBytes})
		if _, err := store.ExecContext(ctx,
			`INSERT INTO turn_diagnostics (id, turn_id, resource_snapshot_json) VALUES (?, ?, ?)`,
			id, id, string(snap)); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	// Ample available RAM: no recommendation.
	for _, id := range []string{"a1", "a2", "a3", "a4"} {
		seed(id, 40*gib)
	}
	rep, err := dom.Repair(ctx, false)
	if err != nil {
		t.Fatalf("ample repair: %v", err)
	}
	if len(rep.Proposed) != 0 {
		t.Fatalf("ample RAM must produce no recommendation, got %+v", rep)
	}

	// SUSTAINED contention: enough recent turns at ~6GB available that the median is contended
	// (a couple of ample samples must not mask a persistently tight box).
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5", "c6", "c7", "c8"} {
		seed(id, 6*gib)
	}
	rep, err = dom.Repair(ctx, true) // even with apply=true this domain only advises.
	if err != nil {
		t.Fatalf("contended repair: %v", err)
	}
	if len(rep.Applied) != 0 {
		t.Fatalf("model-fit is advisory: it must never apply, got %+v", rep.Applied)
	}
	if len(rep.Proposed) != 1 || !strings.Contains(rep.Proposed[0].Summary, "qwen2.5-7b") {
		t.Fatalf("contended host must propose the fitting 7B, got %+v", rep.Proposed)
	}
}

// A mixture-of-experts model must not be downsized on a footprint derived from its file size.
//
// THE DEFECT THIS PINS. The estimate is file size times a runtime-overhead ratio, which holds for
// a dense model because every weight is touched on every token. A MoE routes each token through a
// fraction of its experts, and llama.cpp maps the file rather than reading it, so what stays
// resident is what is actually used. Qwen3-30B-A3B is 17.3 GB on disk and runs about 3B active:
// sized by the file it appears to need ~20 GB, which on a contended host reads as "does not fit"
// and yields a confident recommendation to abandon a model that is very likely fine and
// measurably FASTER than the alternatives, since it already outruns the 4.4 GB 7B.
//
// Silence is the honest answer until the footprint is measured rather than derived. A wrong
// recommendation is worse than none here, because this one tells the operator to give up their
// best-performing local model.
func TestConcludeModelFit_MoEIsNotDownsizedOnAFileSizeEstimate(t *testing.T) {
	// Identical inputs to the dense case that DOES recommend a downsize, so the MoE flag is
	// demonstrably the only thing that changed the answer.
	dense := concludeModelFit(uint64(11.25*gib), "Qwen2.5 14B", 6*gib, false)
	if dense == nil {
		t.Fatal("fixture is wrong: these inputs must produce a downsize for a dense model")
	}
	if moe := concludeModelFit(uint64(11.25*gib), "Qwen3-30B-A3B", 6*gib, true); moe != nil {
		t.Fatalf("a MoE was told to downsize on an estimate that cannot describe it: %+v", moe)
	}
}

func TestMedianAvailableBytes_CreditsResidentLocalModelWhenNotSwapping(t *testing.T) {
	// 32 GiB Mac running llama-server (~19 GiB RSS) with ~2 GiB free and low swap.
	snaps := []hostresources.Snapshot{
		{MemoryTotalBytes: 32 * gib, MemoryAvailableBytes: 2 * gib, LocalModelRSSBytes: 19 * gib, SwapUsedPercent: 5},
		{MemoryTotalBytes: 32 * gib, MemoryAvailableBytes: 2 * gib, LocalModelRSSBytes: 19 * gib, SwapUsedPercent: 6},
		{MemoryTotalBytes: 32 * gib, MemoryAvailableBytes: 2 * gib, LocalModelRSSBytes: 19 * gib, SwapUsedPercent: 7},
	}
	avail := medianAvailableBytes(snaps)
	if avail != 21*gib {
		t.Fatalf("medianAvailableBytes = %d, want %d (available + resident llama-server RSS)", avail, uint64(21*gib))
	}
	if rec := concludeModelFit(uint64(5.5*gib), "Gemma 4", avail, false); rec != nil {
		t.Fatalf("should not recommend downsizing when resident model + free RAM covers footprint: %+v", rec)
	}

	// When the host IS actively paging into swap (>50%), do NOT credit resident RSS.
	swapping := []hostresources.Snapshot{
		{MemoryTotalBytes: 16 * gib, MemoryAvailableBytes: 2 * gib, LocalModelRSSBytes: 10 * gib, SwapUsedPercent: 65},
		{MemoryTotalBytes: 16 * gib, MemoryAvailableBytes: 2 * gib, LocalModelRSSBytes: 10 * gib, SwapUsedPercent: 70},
		{MemoryTotalBytes: 16 * gib, MemoryAvailableBytes: 2 * gib, LocalModelRSSBytes: 10 * gib, SwapUsedPercent: 75},
	}
	if got := medianAvailableBytes(swapping); got != 2*gib {
		t.Fatalf("under heavy swap, medianAvailableBytes = %d, want %d", got, uint64(2*gib))
	}
}

func TestModelFitDomain_SkipsDormantBundledGGUFWhenExternalPrimaryActive(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.Primary = "llama-cpp/MiniCPM-o-5_5-DERISKED-Q4_K_M.gguf"
	cfg.Models.LocalChatHost.GGUF = core.GGUFSpecConfig{
		File: "qwen2.5-7b-instruct-q4_k_m.gguf",
		Size: 4 * gib,
	}
	dom := modelFitDomain{store: nil, cfg: &cfg}
	rep, err := dom.Repair(t.Context(), false)
	if err != nil {
		t.Fatalf("Repair error: %v", err)
	}
	if len(rep.Proposed) != 0 {
		t.Fatalf("dormant bundled GGUF must not emit advisories when external primary is active; got %+v", rep.Proposed)
	}
}
