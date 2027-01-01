package llm

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/core"
)

// OrphanedGGUFs must reclaim only weights NOT in active use, and MUST NEVER
// return the active embedder or the enabled chat host model — deleting its
// result can never remove an in-use model. Encodes WHY: GC is destructive, so a
// pinned/active weight surfacing here would be a data-loss defect.
func TestOrphanedGGUFs_NeverReturnsActiveWeights(t *testing.T) {
	dir := t.TempDir()
	embedDir := filepath.Join(dir, "embedder")
	if err := os.MkdirAll(embedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	chat := "Qwen2.5-7B-Instruct-Q4_K_M.gguf"
	orphan := "phi4-mini-old.gguf"
	for _, f := range []string{BundledNomicGGUF.File, chat, orphan, "notes.txt"} {
		if err := os.WriteFile(filepath.Join(embedDir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db") // InstanceDir -> dir
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF.File = chat

	got, err := OrphanedGGUFs(cfg)
	if err != nil {
		t.Fatalf("OrphanedGGUFs: %v", err)
	}
	if len(got) != 1 || got[0].Name != orphan {
		names := make([]string, len(got))
		for i, g := range got {
			names[i] = g.Name
		}
		t.Fatalf("orphans = %v, want only %q (active embedder + chat + non-gguf excluded)", names, orphan)
	}

	// With the chat host DISABLED, its weight becomes reclaimable, but the
	// embedder pin must still never be an orphan.
	cfg.Models.LocalChatHost.Enable = false
	got, err = OrphanedGGUFs(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range got {
		if g.Name == BundledNomicGGUF.File {
			t.Fatalf("the active embedder weight %q must never be GC-eligible", g.Name)
		}
	}
	if len(got) != 2 {
		t.Fatalf("disabled chat host: orphans = %d, want 2 (old phi + now-unreferenced chat)", len(got))
	}
}

// brokenLinkEnv builds an embedder dir holding one real orphan weight and two
// DANGLING symlinks -- one unreferenced, one pinned as the chat host model. The
// dangling link is the shape actually found on a dev instance: a cross-instance
// link to weights that were later deleted on the other side.
func brokenLinkEnv(t *testing.T) (*core.Config, string) {
	t.Helper()
	dir := t.TempDir()
	embedDir := filepath.Join(dir, "embedder")
	if err := os.MkdirAll(embedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{BundledNomicGGUF.File, "real-orphan.gguf"} {
		if err := os.WriteFile(filepath.Join(embedDir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gone := filepath.Join(dir, "gone")
	for _, f := range []string{"dangling-orphan.gguf", "dangling-pinned.gguf"} {
		if err := os.Symlink(filepath.Join(gone, f), filepath.Join(embedDir, f)); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db") // InstanceDir -> dir
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF.File = "dangling-pinned.gguf"
	return cfg, embedDir
}

// A dangling link must NOT be reported as an orphaned model WEIGHT.
//
// Encodes WHY: the orphan-gguf reclaim class is consent-gated because deleting a
// real weight costs a multi-gigabyte re-download. A dangling link holds no weights
// at all, so filing it under that class applies the expensive-weight protection to
// a 55-byte pointer -- which is exactly why two of them sat unreclaimed on a dev
// instance forever. Misclassification here silently disables routine cleanup.
func TestOrphanedGGUFs_ExcludesBrokenLinks(t *testing.T) {
	cfg, _ := brokenLinkEnv(t)

	got, err := OrphanedGGUFs(cfg)
	if err != nil {
		t.Fatalf("OrphanedGGUFs: %v", err)
	}
	for _, g := range got {
		if g.Name == "dangling-orphan.gguf" {
			t.Fatalf("dangling link %q was reported as an orphaned model weight; it holds no "+
				"weights, so the consent gate that protects real weights must not apply to it", g.Name)
		}
	}
	if len(got) != 1 || got[0].Name != "real-orphan.gguf" {
		names := make([]string, len(got))
		for i, g := range got {
			names[i] = g.Name
		}
		t.Fatalf("orphans = %v, want only [real-orphan.gguf]", names)
	}
}

// BrokenGGUFs must find every .gguf entry that does not resolve to real bytes,
// including one the config PINS.
//
// Encodes WHY: referencedGGUFFiles protects the pinned weight by NAME so GC can
// never delete an in-use model. That protection is correct, but it means a pinned
// weight is never examined -- so a broken one is invisible to every reclaim path.
// Reporting it (rather than reclaiming it) is the honest outcome: deleting a pinned
// weight fixes nothing, and re-provisioning is what actually restores it.
func TestBrokenGGUFs_ReportsDanglingLinksIncludingPinned(t *testing.T) {
	cfg, embedDir := brokenLinkEnv(t)

	got, err := BrokenGGUFs(cfg)
	if err != nil {
		t.Fatalf("BrokenGGUFs: %v", err)
	}
	byName := map[string]BrokenGGUF{}
	for _, b := range got {
		byName[b.Name] = b
	}
	if len(got) != 2 {
		t.Fatalf("broken = %d %v, want 2 (both dangling links; intact files are not broken)", len(got), byName)
	}

	orphan, ok := byName["dangling-orphan.gguf"]
	if !ok {
		t.Fatal("the unreferenced dangling link must be reported")
	}
	if orphan.Referenced {
		t.Error("an unreferenced dangling link must not be marked Referenced; it is free to reclaim")
	}
	if orphan.Path != filepath.Join(embedDir, "dangling-orphan.gguf") {
		t.Errorf("Path = %q, want it inside the embedder dir", orphan.Path)
	}
	if orphan.Target == "" {
		t.Error("Target must name what the link points at, so the report can say what went missing")
	}

	pinned, ok := byName["dangling-pinned.gguf"]
	if !ok {
		t.Fatal("a PINNED weight that does not resolve must be reported: nothing else ever examines it")
	}
	if !pinned.Referenced {
		t.Error("the pinned weight must be marked Referenced so a caller never reclaims it")
	}
}

// An intact link is NOT broken: it resolves to real bytes and is a legitimate way
// to share large weights. Encodes WHY: treating every symlink as broken would
// delete working models.
func TestBrokenGGUFs_IntactLinkIsNotBroken(t *testing.T) {
	dir := t.TempDir()
	embedDir := filepath.Join(dir, "embedder")
	if err := os.MkdirAll(embedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	resolved := filepath.Join(dir, "elsewhere.gguf")
	if err := os.WriteFile(resolved, []byte("weights"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(resolved, filepath.Join(embedDir, "linked.gguf")); err != nil {
		t.Fatal(err)
	}
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db")

	got, err := BrokenGGUFs(cfg)
	if err != nil {
		t.Fatalf("BrokenGGUFs: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("broken = %v, want none: an intact link resolves to real weights", got)
	}
}

// KOP-58: a pinned multipart GGUF must protect all sibling shards from GC, while
// an unreferenced/abandoned multipart shard (e.g. only part 3/3) is reclaimable.
func TestOrphanedGGUFs_ProtectsPinnedMultipartShardsAndReclaimsAbandonedMultipart(t *testing.T) {
	dir := t.TempDir()
	embedDir := filepath.Join(dir, "embedder")
	if err := os.MkdirAll(embedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := []string{
		BundledNomicGGUF.File,
		"qwen3-30b-q4_k_m-00001-of-00003.gguf",
		"qwen3-30b-q4_k_m-00002-of-00003.gguf",
		"qwen3-30b-q4_k_m-00003-of-00003.gguf",
		"qwen2.5-coder-32b-q4_0-00003-of-00003.gguf",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(embedDir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db")
	cfg.Models.LocalChatHost.Enable = true
	cfg.Models.LocalChatHost.GGUF.File = "qwen3-30b-q4_k_m-00001-of-00003.gguf"

	got, err := OrphanedGGUFs(cfg)
	if err != nil {
		t.Fatalf("OrphanedGGUFs: %v", err)
	}
	if len(got) != 1 || got[0].Name != "qwen2.5-coder-32b-q4_0-00003-of-00003.gguf" {
		t.Fatalf("orphans = %+v, want only the abandoned multipart shard", got)
	}
}

// KOP-58: stale *.gguf.part files from aborted downloads are reclaimable, while
// freshly-modified *.gguf.part files (active downloads) are left untouched.
func TestOrphanedGGUFs_ReclaimsStalePartFilesAndSkipsFreshPartFiles(t *testing.T) {
	dir := t.TempDir()
	embedDir := filepath.Join(dir, "embedder")
	if err := os.MkdirAll(embedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stalePart := filepath.Join(embedDir, "abandoned-model.gguf.part")
	freshPart := filepath.Join(embedDir, "downloading-now.gguf.part")
	for _, p := range []string{stalePart, freshPart} {
		if err := os.WriteFile(p, []byte("partial"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-2 * ggufPartStaleAfter)
	if err := os.Chtimes(stalePart, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(dir, "state.db")

	got, err := OrphanedGGUFs(cfg)
	if err != nil {
		t.Fatalf("OrphanedGGUFs: %v", err)
	}
	if len(got) != 1 || got[0].Name != "abandoned-model.gguf.part" {
		t.Fatalf("orphans = %+v, want only stale abandoned-model.gguf.part", got)
	}
}
