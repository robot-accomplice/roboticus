package daemon

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
)

func TestObsidianVaultSearch_RescansOnIntervalAndSurfacesNewNotes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "initial.md"), []byte("# Initial Note\nalpha"), 0o600); err != nil {
		t.Fatalf("write initial note: %v", err)
	}

	v := agent.NewObsidianVault(agent.ObsidianConfig{VaultPath: dir})
	if err := v.Scan(); err != nil {
		t.Fatalf("initial scan: %v", err)
	}

	curTime := time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC)
	search := newObsidianVaultSearch(v, dir)
	search.lastScanned = curTime
	search.now = func() time.Time { return curTime }

	// Add a new note after construction.
	if err := os.WriteFile(filepath.Join(dir, "quarterly-plan.md"), []byte("# Quarterly Plan\nzephyr roadmap"), 0o600); err != nil {
		t.Fatalf("write new note: %v", err)
	}

	// Before interval elapses, cached vault is used (no rescan yet).
	curTime = curTime.Add(obsidianVaultRescanInterval - time.Second)
	if got := search.SearchVault("zephyr", 5); len(got) != 0 {
		t.Fatalf("expected no rescan before interval, got %+v", got)
	}

	// Once interval elapses, rescan runs and surfaces the newly added note with an
	// absolute path so read_file resolves it inside the vault instead of the workspace.
	curTime = curTime.Add(2 * time.Second)
	got := search.SearchVault("zephyr", 5)
	if len(got) == 0 {
		t.Fatal("expected rescan after interval to surface newly added note")
	}
	wantPath := filepath.Join(dir, "quarterly-plan.md")
	if got[0].Path != wantPath {
		t.Fatalf("VaultNote.Path = %q, want %q", got[0].Path, wantPath)
	}
}

func TestFilterReadOnlyCatalog_DropsMutatingTools(t *testing.T) {
	in := []agenttools.ToolCatalogEntry{
		{Name: "read_file", Description: "Read a file"},
		{Name: "orchestrate-subagents", Description: "Delegate to subagents"},
		{Name: "write_file", Description: "Write a file"},
		{Name: "recall_memory", Description: "Recall memory"},
	}
	got := filterReadOnlyCatalog(in)
	if len(got) != 2 || got[0].Name != "read_file" || got[1].Name != "recall_memory" {
		t.Fatalf("filterReadOnlyCatalog = %+v, want [read_file, recall_memory]", got)
	}
}
