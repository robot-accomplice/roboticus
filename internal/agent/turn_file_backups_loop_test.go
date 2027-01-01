package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

// TestTurnFileBackups_TwoRequestsInOneSessionPreserveBothVersions reproduces #359:
// two separate requests (two Loops) in the same session modify the same file; both
// earlier versions (ORIGINAL and FIRST EDIT) must remain intact in distinct backup
// files and neither backup may overwrite the other.
func TestTurnFileBackups_TwoRequestsInOneSessionPreserveBothVersions(t *testing.T) {
	ws := t.TempDir()
	backupRoot := filepath.Join(t.TempDir(), "turn-backups")
	mainPath := filepath.Join(ws, "main.go")
	if err := os.WriteFile(mainPath, []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatalf("seed main.go: %v", err)
	}

	sess := NewSession("sess-two-reqs", "agent-1", "TestBot")
	sess.Workspace = ws
	sess.AllowedPaths = []string{ws}

	writeTool := &agenttools.WriteFileTool{}

	// Request 1: new Loop writes FIRST EDIT.
	loop1 := &Loop{config: LoopConfig{TurnBackupRoot: backupRoot}}
	res1, err := writeTool.Execute(context.Background(), `{"path":"./main.go","content":"FIRST EDIT"}`, loop1.buildToolContext(sess))
	if err != nil {
		t.Fatalf("request 1 write: %v", err)
	}
	var meta1 map[string]any
	if err := json.Unmarshal(res1.Metadata, &meta1); err != nil {
		t.Fatalf("unmarshal meta1: %v", err)
	}
	backup1, _ := meta1["backup_path"].(string)
	if backup1 == "" {
		t.Fatalf("request 1 missing backup_path: %+v", meta1)
	}

	// Request 2: new Loop on the SAME session writes SECOND EDIT.
	loop2 := &Loop{config: LoopConfig{TurnBackupRoot: backupRoot}}
	res2, err := writeTool.Execute(context.Background(), `{"path":"./main.go","content":"SECOND EDIT"}`, loop2.buildToolContext(sess))
	if err != nil {
		t.Fatalf("request 2 write: %v", err)
	}
	var meta2 map[string]any
	if err := json.Unmarshal(res2.Metadata, &meta2); err != nil {
		t.Fatalf("unmarshal meta2: %v", err)
	}
	backup2, _ := meta2["backup_path"].(string)
	if backup2 == "" {
		t.Fatalf("request 2 missing backup_path: %+v", meta2)
	}
	if backup1 == backup2 {
		t.Fatalf("request 1 and request 2 collided on backup_path %q", backup1)
	}

	b1, err := os.ReadFile(backup1)
	if err != nil {
		t.Fatalf("read backup1: %v", err)
	}
	if string(b1) != "ORIGINAL" {
		t.Fatalf("backup1 = %q, want ORIGINAL (second request overwrote first backup)", string(b1))
	}

	b2, err := os.ReadFile(backup2)
	if err != nil {
		t.Fatalf("read backup2: %v", err)
	}
	if string(b2) != "FIRST EDIT" {
		t.Fatalf("backup2 = %q, want FIRST EDIT", string(b2))
	}
}

// TestTurnFileBackups_GuardRetrySharesRequestLedgerPreservesOriginal verifies #359:
// when guard_retry invokes a second Loop for the SAME request (same ActiveTurnID),
// both attempts share one backup directory and manifest, so the retry NEVER replaces
// the pre-request ORIGINAL backup with FIRST EDIT.
func TestTurnFileBackups_GuardRetrySharesRequestLedgerPreservesOriginal(t *testing.T) {
	ws := t.TempDir()
	backupRoot := filepath.Join(t.TempDir(), "turn-backups")
	mainPath := filepath.Join(ws, "main.go")
	if err := os.WriteFile(mainPath, []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatalf("seed main.go: %v", err)
	}

	sess := NewSession("sess-guard-retry", "agent-1", "TestBot")
	sess.Workspace = ws
	sess.AllowedPaths = []string{ws}
	sess.SetActiveTurnID("turn-req-42")

	writeTool := &agenttools.WriteFileTool{}

	// Attempt 1 of turn-req-42 writes FIRST EDIT.
	attempt1 := &Loop{config: LoopConfig{TurnBackupRoot: backupRoot}}
	res1, err := writeTool.Execute(context.Background(), `{"path":"./main.go","content":"FIRST EDIT"}`, attempt1.buildToolContext(sess))
	if err != nil {
		t.Fatalf("attempt 1 write: %v", err)
	}
	var meta1 map[string]any
	if err := json.Unmarshal(res1.Metadata, &meta1); err != nil {
		t.Fatalf("unmarshal meta1: %v", err)
	}
	backup1, _ := meta1["backup_path"].(string)

	// Guard retry (new Loop, SAME session + SAME ActiveTurnID) writes RETRY EDIT.
	attempt2 := &Loop{config: LoopConfig{TurnBackupRoot: backupRoot}}
	res2, err := writeTool.Execute(context.Background(), `{"path":"./main.go","content":"RETRY EDIT"}`, attempt2.buildToolContext(sess))
	if err != nil {
		t.Fatalf("guard retry write: %v", err)
	}
	var meta2 map[string]any
	if err := json.Unmarshal(res2.Metadata, &meta2); err != nil {
		t.Fatalf("unmarshal meta2: %v", err)
	}
	backup2, _ := meta2["backup_path"].(string)
	if backup2 != backup1 {
		t.Fatalf("guard retry created a different backup path: got %q, want %q", backup2, backup1)
	}

	gotBackup, err := os.ReadFile(backup1)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(gotBackup) != "ORIGINAL" {
		t.Fatalf("backup content = %q, want ORIGINAL (guard retry overwrote pre-request copy)", string(gotBackup))
	}
}
