package llm

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// KOP-173: Shared GGUF cache points multiple instances at one directory, while
// non-primary instances (gguf_cache_read_only=true) can read verified weights
// but never write to or garbage-collect the shared cache.
func TestSharedGGUFCache_PathReadOnlyAndGCGuard(t *testing.T) {
	sharedDir := t.TempDir()
	instanceDir := t.TempDir()

	payload := []byte("fake-gguf-weights-bytes")
	sum := sha256.Sum256(payload)
	spec := GGUFSpec{
		File:   "qwen3-30b.gguf",
		SHA256: hex.EncodeToString(sum[:]),
		Size:   int64(len(payload)),
	}
	otherWeight := "other-instance-model.gguf"
	if err := os.WriteFile(filepath.Join(sharedDir, spec.File), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, otherWeight), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}

	roCfg := &core.Config{}
	roCfg.Database.Path = filepath.Join(instanceDir, "state.db")
	roCfg.Models.GGUFCacheDir = sharedDir
	roCfg.Models.GGUFCacheReadOnly = true

	if got := BundledGGUFPath(roCfg, spec); got != filepath.Join(sharedDir, spec.File) {
		t.Fatalf("BundledGGUFPath = %q, want %q", got, filepath.Join(sharedDir, spec.File))
	}

	// Valid verified weight in read-only cache is accepted without writing.
	alreadyValid, err := EnsureGGUFCacheWritable(roCfg, spec)
	if err != nil || !alreadyValid {
		t.Fatalf("EnsureGGUFCacheWritable(valid) = (%v, %v), want (true, nil)", alreadyValid, err)
	}

	// Missing weight in read-only cache must fail loud rather than download/write.
	missingSpec := GGUFSpec{File: "missing.gguf", SHA256: "deadbeef"}
	if _, err := EnsureGGUFCacheWritable(roCfg, missingSpec); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("EnsureGGUFCacheWritable(missing) err = %v, want read-only refusal", err)
	}

	// GC on a read-only shared cache must return zero orphans (never delete primary's weights).
	orphans, err := OrphanedGGUFs(roCfg)
	if err != nil {
		t.Fatalf("OrphanedGGUFs(read-only): %v", err)
	}
	if len(orphans) != 0 {
		t.Fatalf("OrphanedGGUFs(read-only) = %+v, want none", orphans)
	}

	// Primary (writable) instance CAN see unreferenced weights in the shared cache.
	rwCfg := *roCfg
	rwCfg.Models.GGUFCacheReadOnly = false
	rwCfg.Models.LocalChatHost.Enable = true
	rwCfg.Models.LocalChatHost.GGUF.File = spec.File
	orphans, err = OrphanedGGUFs(&rwCfg)
	if err != nil {
		t.Fatalf("OrphanedGGUFs(primary): %v", err)
	}
	if len(orphans) != 1 || orphans[0].Name != otherWeight {
		t.Fatalf("OrphanedGGUFs(primary) = %+v, want only %q", orphans, otherWeight)
	}
}
