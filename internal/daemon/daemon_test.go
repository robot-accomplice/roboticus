package daemon

import (
	"testing"

	"github.com/kardianos/service"

	"roboticus/internal/agent/skills"
	"roboticus/internal/core"
)

func TestServiceConfig(t *testing.T) {
	cfg := ServiceConfig()
	if cfg == nil {
		t.Fatal("should not be nil")
	}
	if cfg.Name != "roboticus" {
		t.Errorf("name = %s", cfg.Name)
	}
	if cfg.DisplayName == "" {
		t.Error("display name should not be empty")
	}
	if cfg.Description == "" {
		t.Error("description should not be empty")
	}
}

func TestNew_InvalidDB(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Database.Path = "/nonexistent/path/test.db"
	_, err := New(&cfg, BootOptions{})
	if err == nil {
		t.Error("should fail with invalid DB path")
	}
}

func TestNew_ValidConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/test.db"

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if d == nil {
		t.Fatal("daemon should not be nil")
	}
	if d.agencySvc == nil {
		t.Fatal("daemon should construct runtime-owned agency service")
	}

	// Test Stop without Start.
	err = d.Stop(nil)
	if err != nil {
		t.Errorf("stop: %v", err)
	}
}

// Daemon must satisfy service.Interface. This is a COMPILE-TIME assertion, which is what it always
// was -- it previously sat inside a Test function whose entire body was this line, so it could not
// fail at runtime while reporting as a passing test. Stated here it fails the build instead.
var _ service.Interface = (*Daemon)(nil)

func TestMergeLoadedSkills_DedupesBySourcePath(t *testing.T) {
	base := []*skills.Skill{{SourcePath: "/tmp/a.md", Manifest: skills.Manifest{Name: "a"}}}
	extra := []*skills.Skill{
		{SourcePath: "/tmp/a.md", Manifest: skills.Manifest{Name: "a-dup"}},
		{SourcePath: "/tmp/b.md", Manifest: skills.Manifest{Name: "b"}},
	}
	merged := mergeLoadedSkills(base, extra)
	if len(merged) != 2 {
		t.Fatalf("merged len = %d, want 2", len(merged))
	}
	if merged[1].Name() != "b" {
		t.Fatalf("second merged skill = %q, want b", merged[1].Name())
	}
}
