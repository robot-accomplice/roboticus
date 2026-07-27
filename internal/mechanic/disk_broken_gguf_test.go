package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// buildBrokenLinkInstance lays out an embedder dir holding, side by side, the two
// things a wholesale apply must treat DIFFERENTLY: a real orphaned weight (costly
// to lose) and a dangling link (holds nothing). It also pins the chat host to a
// dangling link, the case reclaim must never touch.
func buildBrokenLinkInstance(t *testing.T) (*core.Config, string) {
	t.Helper()
	inst := t.TempDir()
	dbPath := filepath.Join(inst, "state.db")
	writeAged(t, dbPath, "LIVE-DB", time.Now())
	configPath := filepath.Join(inst, "roboticus.toml")
	writeAged(t, configPath, "LIVE-CONFIG", time.Now())

	emb := filepath.Join(inst, "embedder")
	writeAged(t, filepath.Join(emb, "real-orphan.gguf"), "actual weights", time.Now())
	writeAged(t, filepath.Join(emb, llm.BundledNomicGGUF.File), "referenced", time.Now())

	// Dangling links: the target directory is never created, mirroring weights
	// deleted out from under a cross-instance link.
	gone := filepath.Join(t.TempDir(), "removed-instance")
	for _, name := range []string{"dangling-orphan.gguf", "dangling-pinned.gguf"} {
		if err := os.Symlink(filepath.Join(gone, name), filepath.Join(emb, name)); err != nil {
			t.Fatal(err)
		}
	}

	cfg := &core.Config{}
	cfg.Database.Path = dbPath
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF.File = "dangling-pinned.gguf"
	return cfg, configPath
}

// A WHOLESALE apply, with no model-weight reclaim grant, must remove a broken
// link while leaving a real orphaned weight alone.
//
// Encodes WHY this distinction is the whole point: the orphan-gguf class is
// consent-gated because losing a real weight costs a multi-gigabyte re-download.
// A dangling link costs nothing to remove and cannot be restored by keeping it, so
// gating it achieved nothing except making it permanently un-reclaimable — which
// is how two of them survived every maintenance pass on a dev instance. If this
// test fails by removing real-orphan.gguf, the consent gate has been weakened
// (data loss); if it fails by keeping dangling-orphan.gguf, the classification
// regressed and routine cleanup is dead again.
func TestDiskDomain_WholesaleApplyReclaimsBrokenLinkNotRealWeight(t *testing.T) {
	cfg, configPath := buildBrokenLinkInstance(t)
	if cfg.Mechanic.DiskReclaimModelWeights {
		t.Fatal("this test must run WITHOUT the weight-reclaim grant")
	}
	emb := filepath.Join(filepath.Dir(configPath), "embedder")

	d := newDiskDomain(cfg, configPath)
	if _, err := d.Repair(context.Background(), true); err != nil {
		t.Fatalf("apply Repair error: %v", err)
	}

	// The broken link is gone: routine hygiene, no operator decision needed.
	if _, err := os.Lstat(filepath.Join(emb, "dangling-orphan.gguf")); !os.IsNotExist(err) {
		t.Errorf("dangling link survived a wholesale apply (err=%v); mechanic must "+
			"reclaim a pointer that holds no weights without an operator grant", err)
	}
	// The real weight survives: only the operator may spend a multi-GB re-download.
	if _, err := os.Stat(filepath.Join(emb, "real-orphan.gguf")); err != nil {
		t.Errorf("real orphaned weight was deleted by a wholesale apply: %v; the consent "+
			"gate protecting multi-gigabyte weights must still hold", err)
	}
	// A PINNED broken link is not reclaim's business: deleting it restores nothing,
	// and ProvisionGGUF re-downloads it when the sidecar next starts.
	if _, err := os.Lstat(filepath.Join(emb, "dangling-pinned.gguf")); err != nil {
		t.Errorf("the pinned (referenced) entry was reclaimed: %v; reclaim must never "+
			"act on a weight the config pins", err)
	}
	// The active embedder is untouched, as in every other reclaim class.
	if _, err := os.Stat(filepath.Join(emb, llm.BundledNomicGGUF.File)); err != nil {
		t.Errorf("the active embedder weight was reclaimed: %v", err)
	}
}

// Propose mode must surface the broken link and mutate nothing — the domain is
// TierProposeOnly, and a check that quietly deletes would break that contract.
func TestDiskDomain_BrokenLinkProposeMutatesNothing(t *testing.T) {
	cfg, configPath := buildBrokenLinkInstance(t)
	emb := filepath.Join(filepath.Dir(configPath), "embedder")

	d := newDiskDomain(cfg, configPath)
	rep, err := d.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("propose Repair error: %v", err)
	}
	if len(rep.Applied) != 0 {
		t.Fatalf("propose applied %d actions; must apply none", len(rep.Applied))
	}
	if _, err := os.Lstat(filepath.Join(emb, "dangling-orphan.gguf")); err != nil {
		t.Fatalf("propose deleted the broken link: %v", err)
	}
	var found bool
	for _, a := range rep.Proposed {
		if strings.Contains(a.Summary, "broken-gguf-link") {
			found = true
		}
	}
	if !found {
		t.Fatalf("propose did not surface the broken link; proposals=%v", rep.Proposed)
	}
}
