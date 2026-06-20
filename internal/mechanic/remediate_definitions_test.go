package mechanic

import (
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

func TestRemediateUnsoundDefinition(t *testing.T) {
	tmp := t.TempDir()
	cfg := &core.Config{}
	cfg.Database.Path = filepath.Join(tmp, "state.db") // grounds InstanceDir = tmp
	skillsDir := filepath.Join(tmp, "skills")
	mustMkdir(t, skillsDir)

	// quarantine a loose .md skill -> moved under <instance>/quarantine/skill, gone from skills
	loose := filepath.Join(skillsDir, "bad.md")
	mustWrite(t, loose, "no frontmatter")
	act, rev, err := RemediateUnsoundDefinition(cfg, ValidationIssue{Kind: "skill", Name: "bad.md", Path: loose}, false)
	if err != nil {
		t.Fatalf("quarantine: %v", err)
	}
	if _, e := os.Stat(loose); !os.IsNotExist(e) {
		t.Fatalf("loose skill should be gone from skills dir")
	}
	if _, e := os.Stat(filepath.Join(tmp, "quarantine", "skill", "bad.md")); e != nil {
		t.Fatalf("quarantined file missing: %v", e)
	}
	if rev == "" || act == "" {
		t.Fatalf("quarantine should report action+reversal")
	}

	// quarantine a structured skill DIR (SKILL.md) -> whole dir moves
	sdir := filepath.Join(skillsDir, "struct")
	mustMkdir(t, sdir)
	mustWrite(t, filepath.Join(sdir, "SKILL.md"), "broken")
	if _, _, err := RemediateUnsoundDefinition(cfg, ValidationIssue{Kind: "skill", Name: "struct", Path: filepath.Join(sdir, "SKILL.md")}, false); err != nil {
		t.Fatalf("quarantine dir: %v", err)
	}
	if _, e := os.Stat(sdir); !os.IsNotExist(e) {
		t.Fatalf("structured skill dir should be moved out")
	}
	if _, e := os.Stat(filepath.Join(tmp, "quarantine", "skill", "struct", "SKILL.md")); e != nil {
		t.Fatalf("quarantined dir missing: %v", e)
	}

	// delete a skill -> gone, no quarantine copy
	del := filepath.Join(skillsDir, "del.md")
	mustWrite(t, del, "x")
	if _, _, err := RemediateUnsoundDefinition(cfg, ValidationIssue{Kind: "skill", Name: "del.md", Path: del}, true); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, e := os.Stat(del); !os.IsNotExist(e) {
		t.Fatalf("deleted skill should be gone")
	}

	// app -> registry-managed error
	if _, _, err := RemediateUnsoundDefinition(cfg, ValidationIssue{Kind: "app", Name: "foo"}, false); err == nil {
		t.Fatalf("app remediation should return a registry-managed error")
	}
}
