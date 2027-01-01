package admin

import (
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

func TestDetectSkillsAlignment_MisalignedWhenConfigPointsAway(t *testing.T) {
	tmp := t.TempDir()
	// Canonical instance skills dir (InstanceDir derives from an absolute DB path).
	canonical := filepath.Join(tmp, "skills")
	if err := os.MkdirAll(filepath.Join(canonical, "api-monitoring"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := core.Config{}
	cfg.Database.Path = filepath.Join(tmp, "state.db")
	cfg.Skills.Directory = filepath.Join(tmp, "workspace") // the misconfiguration

	a := detectSkillsAlignment(cfg)
	if !a.Misaligned {
		t.Fatalf("expected misaligned (configured=%s canonical=%s)", a.Configured, a.Canonical)
	}
	if a.Canonical != filepath.Clean(canonical) {
		t.Fatalf("canonical = %s, want %s", a.Canonical, canonical)
	}
	if a.Current != a.Canonical {
		t.Fatalf("current should be the populated canonical dir, got %s", a.Current)
	}
	if len(a.CanonicalSkills) != 1 || a.CanonicalSkills[0] != "api-monitoring" {
		t.Fatalf("canonical skills = %v, want [api-monitoring]", a.CanonicalSkills)
	}
}

func TestDetectSkillsAlignment_AlignedWhenDefault(t *testing.T) {
	tmp := t.TempDir()
	cfg := core.Config{}
	cfg.Database.Path = filepath.Join(tmp, "state.db")
	cfg.Skills.Directory = "" // unset -> resolves to InstanceDir/skills (canonical)

	a := detectSkillsAlignment(cfg)
	if a.Misaligned {
		t.Fatalf("default skills dir must be aligned (configured=%s canonical=%s)", a.Configured, a.Canonical)
	}
}

func TestMergeSkillEntries_NeverOverwrites(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	// src: a dir-skill that collides with dst, and a fresh .md skill.
	if err := os.MkdirAll(filepath.Join(src, "shared-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "shared-skill", "SKILL.md"), []byte("from-src"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "fresh.md"), []byte("fresh"), 0o644); err != nil {
		t.Fatal(err)
	}
	// dst already has shared-skill with different content.
	if err := os.MkdirAll(filepath.Join(dst, "shared-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "shared-skill", "SKILL.md"), []byte("KEEP-ME"), 0o644); err != nil {
		t.Fatal(err)
	}

	copied, skipped, err := mergeSkillEntries(src, dst)
	if err != nil {
		t.Fatalf("mergeSkillEntries: %v", err)
	}
	if len(skipped) != 1 || skipped[0] != "shared-skill" {
		t.Fatalf("skipped = %v, want [shared-skill]", skipped)
	}
	if len(copied) != 1 || copied[0] != "fresh.md" {
		t.Fatalf("copied = %v, want [fresh.md]", copied)
	}
	// The colliding skill must be untouched (never overwritten).
	got, _ := os.ReadFile(filepath.Join(dst, "shared-skill", "SKILL.md"))
	if string(got) != "KEEP-ME" {
		t.Fatalf("existing skill was overwritten: %q", got)
	}
	// The fresh skill must have been copied.
	if _, err := os.Stat(filepath.Join(dst, "fresh.md")); err != nil {
		t.Fatalf("fresh.md not copied: %v", err)
	}
}
