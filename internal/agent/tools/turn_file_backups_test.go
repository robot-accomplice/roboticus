package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTurnFileBackupLedger_PreservesPreTurnBytesAndRestores(t *testing.T) {
	ws := t.TempDir()
	backupDir := filepath.Join(t.TempDir(), "backups")
	mainPath := filepath.Join(ws, "main.go")
	orig := "package main\nfunc main() { println(\"orig\") }\n"
	if err := os.WriteFile(mainPath, []byte(orig), 0o644); err != nil {
		t.Fatalf("seed main.go: %v", err)
	}

	ledger := NewTurnFileBackupLedger(backupDir)
	tctx := &Context{
		Workspace:    ws,
		AllowedPaths: []string{ws},
		FileBackups:  ledger,
	}

	// First edit: snapshots original bytes and reports backup in output & metadata.
	editTool := &EditFileTool{}
	res1, err := editTool.Execute(context.Background(), `{"path":"./main.go","old_text":"orig","new_text":"v1"}`, tctx)
	if err != nil {
		t.Fatalf("first edit_file: %v", err)
	}
	var meta1 map[string]any
	if err := json.Unmarshal(res1.Metadata, &meta1); err != nil {
		t.Fatalf("unmarshal metadata: %v", err)
	}
	backupPath, _ := meta1["backup_path"].(string)
	if backupPath == "" {
		t.Fatalf("expected backup_path in metadata, got %+v", meta1)
	}
	if !strings.Contains(res1.Output, backupPath) {
		t.Fatalf("expected backup path reported in output, got %q", res1.Output)
	}

	// Second edit in same turn must NOT overwrite the pre-turn backup.
	writeTool := &WriteFileTool{}
	if _, err := writeTool.Execute(context.Background(), `{"path":"main.go","content":"package main\n// v2\n"}`, tctx); err != nil {
		t.Fatalf("second write_file: %v", err)
	}

	// Creating a brand-new file in the same turn is tracked as Existed=false.
	newPath := filepath.Join(ws, "created.txt")
	if _, err := writeTool.Execute(context.Background(), `{"path":"created.txt","content":"hello"}`, tctx); err != nil {
		t.Fatalf("write created.txt: %v", err)
	}

	changed := ledger.ChangedFiles()
	if len(changed) != 2 {
		t.Fatalf("ChangedFiles len = %d, want 2 (%+v)", len(changed), changed)
	}
	if !changed[0].Existed || changed[1].Existed {
		t.Fatalf("unexpected Existed flags: %+v", changed)
	}

	// RestoreAll reverts main.go to exact pre-turn bytes and removes created.txt.
	if err := ledger.RestoreAll(tctx.GetFS()); err != nil {
		t.Fatalf("RestoreAll: %v", err)
	}
	got, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read restored main.go: %v", err)
	}
	if string(got) != orig {
		t.Fatalf("restored main.go = %q, want %q", string(got), orig)
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatalf("expected newly created %s to be removed on RestoreAll, err=%v", newPath, err)
	}

	// Verify ObsidianWriteTool also snapshots before modifying an existing note.
	vault := t.TempDir()
	notePath := filepath.Join(vault, "Daily.md")
	if err := os.WriteFile(notePath, []byte("# Original Note"), 0o644); err != nil {
		t.Fatalf("seed note: %v", err)
	}
	obsLedger := NewTurnFileBackupLedger(filepath.Join(t.TempDir(), "obs-backups"))
	obsCtx := &Context{
		Workspace:    ws,
		AllowedPaths: []string{vault},
		FileBackups:  obsLedger,
	}
	obsTool := &ObsidianWriteTool{VaultPath: vault}
	resObs, err := obsTool.Execute(context.Background(), fmt.Sprintf(`{"path":%q,"content":"# Overwritten"}`, "Daily"), obsCtx)
	if err != nil {
		t.Fatalf("ObsidianWriteTool: %v", err)
	}
	var metaObs map[string]any
	if err := json.Unmarshal(resObs.Metadata, &metaObs); err != nil {
		t.Fatalf("unmarshal obsidian metadata: %v", err)
	}
	if metaObs["backup_path"] == "" || metaObs["backup_path"] == nil {
		t.Fatalf("expected backup_path for ObsidianWriteTool, got %+v", metaObs)
	}
	if err := obsLedger.RestoreAll(obsCtx.GetFS()); err != nil {
		t.Fatalf("obsLedger.RestoreAll: %v", err)
	}
	gotNote, err := os.ReadFile(notePath)
	if err != nil {
		t.Fatalf("read restored note: %v", err)
	}
	if string(gotNote) != "# Original Note" {
		t.Fatalf("restored note = %q, want # Original Note", string(gotNote))
	}
}

func TestTurnFileBackupLedger_NeverOverwritesExistingCopyAndPrunesOldRequests(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "001-main.go.bak")
	if err := os.WriteFile(existing, []byte("DO NOT OVERWRITE"), 0o600); err != nil {
		t.Fatalf("seed existing backup: %v", err)
	}
	if err := writeExclusiveFile(existing, []byte("NEW")); err == nil {
		t.Fatal("expected writeExclusiveFile to fail when target backup already exists")
	}
	got, err := os.ReadFile(existing)
	if err != nil || string(got) != "DO NOT OVERWRITE" {
		t.Fatalf("existing backup was altered: %q (err=%v)", string(got), err)
	}

	// Verify retention pruning keeps the newest maxKeep directories and the active one.
	root := t.TempDir()
	ws := t.TempDir()
	f := filepath.Join(ws, "a.txt")
	if err := os.WriteFile(f, []byte("v0"), 0o644); err != nil {
		t.Fatalf("seed a.txt: %v", err)
	}
	for i := 1; i <= 5; i++ {
		l := NewTurnFileBackupLedgerForRequest(root, "sess-prune", fmt.Sprintf("req-%02d", i))
		l.maxRetention = 3
		if _, err := l.SnapshotBeforeWrite(OSFileSystem{}, f); err != nil {
			t.Fatalf("snapshot %d: %v", i, err)
		}
	}
	manifests, err := ListSessionTurnBackups(root, "sess-prune")
	if err != nil {
		t.Fatalf("ListSessionTurnBackups: %v", err)
	}
	if len(manifests) != 3 {
		t.Fatalf("retained manifests = %d, want 3", len(manifests))
	}
}

func TestBashTool_OutputStatesChangesCannotBeUndone(t *testing.T) {
	mr := &mockRunner{stdout: []byte("ok\n")}
	tool := &BashTool{}
	tctx := &Context{Workspace: "/workspace", Runner: mr, BashUnconfined: true}
	res, err := tool.Execute(context.Background(), `{"command":"echo ok"}`, tctx)
	if err != nil {
		t.Fatalf("BashTool.Execute: %v", err)
	}
	if !strings.Contains(res.Output, "cannot be undone") {
		t.Fatalf("BashTool output = %q, want clear note that shell changes cannot be undone", res.Output)
	}
	var meta map[string]any
	if err := json.Unmarshal(res.Metadata, &meta); err != nil {
		t.Fatalf("unmarshal BashTool metadata: %v", err)
	}
	if meta["reversible"] != false {
		t.Fatalf("BashTool metadata reversible = %v, want false", meta["reversible"])
	}
}
