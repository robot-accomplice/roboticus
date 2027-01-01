package mechanic

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// A reclaim MUST NOT act on an instance the config did not name.
//
// Encodes WHY, and this is not hypothetical: a unit test passed an empty
// &core.Config{}, core.InstanceDir fell back to the operator's live ~/.roboticus,
// and under an empty config nothing counts as a referenced weight, so every GGUF
// in the real production instance read as an orphan. The prompt auto-confirmed and
// the reclaim removed 9 GB of model weights. The tier gate, the consent gate and
// the referenced-weight guard all worked correctly; they were aimed at the wrong
// instance.
//
// The test plants a decoy in a directory that MUST never be scanned and proves the
// domain proposes nothing at all, because "I cannot tell which instance this is"
// and "delete this instance's contents" must never combine into a guess.
func TestDiskDomain_RefusesAnInstanceTheConfigDidNotName(t *testing.T) {
	decoyHome := t.TempDir()
	// Point the process-wide fallback at a temp dir so this test can prove the
	// refusal without going anywhere near a real instance.
	previous := core.SetHomeDirOverride(decoyHome)
	t.Cleanup(func() { core.SetHomeDirOverride(previous) })

	emb := filepath.Join(decoyHome, ".roboticus", "embedder")
	if err := os.MkdirAll(emb, 0o755); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(emb, "precious-weights.gguf")
	if err := os.WriteFile(decoy, []byte("9GB of model, pretend"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Exactly the shape that caused the loss: no Database.Path, so InstanceDir has
	// nothing to derive from.
	cfg := &core.Config{}
	d := newDiskDomain(cfg, "")

	rep, err := d.Repair(context.Background(), true)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if len(rep.Applied) != 0 || len(rep.Proposed) != 0 {
		t.Fatalf("an unnamed instance produced %d applied / %d proposed actions; it must produce none",
			len(rep.Applied), len(rep.Proposed))
	}
	if _, err := os.Stat(decoy); err != nil {
		t.Fatalf("the decoy weight was reclaimed from a fallback instance: %v", err)
	}
}

// The same refusal at the enumeration chokepoint, which models gc also uses.
func TestOrphanEnumeration_RefusesAnInstanceTheConfigDidNotName(t *testing.T) {
	decoyHome := t.TempDir()
	previous := core.SetHomeDirOverride(decoyHome)
	t.Cleanup(func() { core.SetHomeDirOverride(previous) })

	emb := filepath.Join(decoyHome, ".roboticus", "embedder")
	if err := os.MkdirAll(emb, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emb, "precious-weights.gguf"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := llm.OrphanedGGUFs(&core.Config{})
	if err != nil {
		t.Fatalf("OrphanedGGUFs: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("enumerated %d deletion candidates for an unnamed instance: %v", len(got), got)
	}
}

// A NAMED instance still works: the guard must refuse guesses, not function.
func TestDiskDomain_NamedInstanceStillReclaims(t *testing.T) {
	inst := t.TempDir()
	dbPath := filepath.Join(inst, "state.db")
	writeAged(t, dbPath, "LIVE-DB", time.Now())
	emb := filepath.Join(inst, "embedder")
	writeAged(t, filepath.Join(emb, "orphan.gguf"), "weights", time.Now())

	cfg := &core.Config{}
	cfg.Database.Path = dbPath
	d := newDiskDomain(cfg, filepath.Join(inst, "roboticus.toml"))

	rep, err := d.Repair(context.Background(), false)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if len(rep.Proposed) == 0 {
		t.Fatal("a NAMED instance proposed nothing; the guard must refuse guesses, not disable the domain")
	}
}
