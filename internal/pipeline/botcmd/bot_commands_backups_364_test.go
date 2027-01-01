package botcmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/session"
)

func execWrite(t *testing.T, ws, backupRoot, sessID, reqID, relPath, content string) {
	t.Helper()
	ledger := agenttools.NewTurnFileBackupLedgerForRequest(backupRoot, sessID, reqID)
	tctx := &agenttools.Context{
		Workspace:   ws,
		FileBackups: ledger,
	}
	tool := &agenttools.WriteFileTool{}
	params := `{"path":"` + relPath + `","content":"` + content + `"}`
	if _, err := tool.Execute(context.Background(), params, tctx); err != nil {
		t.Fatalf("write_file(%s, %s): %v", reqID, relPath, err)
	}
}

// #364: Two /undo commands after two requests restore v0 (second /undo steps to r1
// instead of repeating r2), and a third /undo reports that nothing remains to undo.
func TestBotCmdUndo_TwoSequentialUndosRestoreV0_364(t *testing.T) {
	ws := t.TempDir()
	backupRoot := t.TempDir()
	target := filepath.Join(ws, "doc.txt")
	if err := os.WriteFile(target, []byte("v0"), 0o644); err != nil {
		t.Fatalf("seed v0: %v", err)
	}

	// r1 writes twice (simulating a retry in the same request).
	execWrite(t, ws, backupRoot, "sess-364", "r1", "doc.txt", "v1a")
	execWrite(t, ws, backupRoot, "sess-364", "r1", "doc.txt", "v1b-retry")
	time.Sleep(2 * time.Millisecond)
	// r2 writes v2.
	execWrite(t, ws, backupRoot, "sess-364", "r2", "doc.txt", "v2")

	h := NewBotCommandHandler(nil, nil)
	h.SetTurnBackupRoot(backupRoot)
	sess := session.New("sess-364", "agent-1", "Bot")

	// First /undo restores r2 -> v1b-retry.
	reply1, err := h.cmdUndo(context.Background(), "", sess)
	if err != nil {
		t.Fatalf("first /undo: %v", err)
	}
	if !strings.Contains(reply1.Content, "r2") {
		t.Fatalf("first /undo should restore r2, got: %s", reply1.Content)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "v1b-retry" {
		t.Fatalf("after first /undo: got %q, want v1b-retry", string(got))
	}

	// Second /undo steps back to r1 -> v0.
	reply2, err := h.cmdUndo(context.Background(), "", sess)
	if err != nil {
		t.Fatalf("second /undo: %v", err)
	}
	if !strings.Contains(reply2.Content, "r1") {
		t.Fatalf("second /undo should restore r1, got: %s", reply2.Content)
	}
	got, _ = os.ReadFile(target)
	if string(got) != "v0" {
		t.Fatalf("after second /undo: got %q, want v0", string(got))
	}

	// Third /undo reports no remaining backups to undo.
	reply3, err := h.cmdUndo(context.Background(), "", sess)
	if err != nil {
		t.Fatalf("third /undo: %v", err)
	}
	if !strings.Contains(reply3.Content, "no remaining backups") {
		t.Fatalf("third /undo should say no remaining backups, got: %s", reply3.Content)
	}
}

// #364: /undo refuses to overwrite later user edits without --force, and --force
// saves a pre-undo safety copy of USER LATER EDIT before restoring.
func TestBotCmdUndo_ProtectsLaterUserEditsAndCopiesBeforeForce_364(t *testing.T) {
	ws := t.TempDir()
	backupRoot := t.TempDir()
	target := filepath.Join(ws, "doc.txt")
	if err := os.WriteFile(target, []byte("v0"), 0o644); err != nil {
		t.Fatalf("seed v0: %v", err)
	}

	execWrite(t, ws, backupRoot, "sess-edit", "r1", "doc.txt", "v1b-retry")
	time.Sleep(2 * time.Millisecond)
	execWrite(t, ws, backupRoot, "sess-edit", "r2", "doc.txt", "v2")

	h := NewBotCommandHandler(nil, nil)
	h.SetTurnBackupRoot(backupRoot)
	sess := session.New("sess-edit", "agent-1", "Bot")

	// Undo r2 -> v1b-retry.
	if _, err := h.cmdUndo(context.Background(), "", sess); err != nil {
		t.Fatalf("undo r2: %v", err)
	}

	// User edits the file after /undo.
	if err := os.WriteFile(target, []byte("USER LATER EDIT"), 0o644); err != nil {
		t.Fatalf("user edit: %v", err)
	}

	// Plain /undo must refuse and preserve USER LATER EDIT.
	reply, err := h.cmdUndo(context.Background(), "", sess)
	if err != nil {
		t.Fatalf("undo with conflict: %v", err)
	}
	if !strings.Contains(reply.Content, "--force") {
		t.Fatalf("expected conflict reply mentioning --force, got: %s", reply.Content)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "USER LATER EDIT" {
		t.Fatalf("plain /undo overwrote user edit: got %q, want USER LATER EDIT", string(got))
	}

	// /undo --force restores v0 AND saves a pre-undo safety copy containing USER LATER EDIT.
	forceReply, err := h.cmdUndo(context.Background(), "--force", sess)
	if err != nil {
		t.Fatalf("undo --force: %v", err)
	}
	got, _ = os.ReadFile(target)
	if string(got) != "v0" {
		t.Fatalf("after /undo --force: got %q, want v0", string(got))
	}
	if !strings.Contains(forceReply.Content, "Pre-undo safety copy") {
		t.Fatalf("expected safety copy location in reply, got: %s", forceReply.Content)
	}

	// Verify USER LATER EDIT exists inside r1's pre-undo backup directory.
	manifests, err := agenttools.ListSessionTurnBackups(backupRoot, "sess-edit")
	if err != nil {
		t.Fatalf("list manifests: %v", err)
	}
	var foundCopy bool
	for _, m := range manifests {
		if m.RequestID != "r1" || m.PreUndoBackupDir == "" {
			continue
		}
		entries, _ := os.ReadDir(m.PreUndoBackupDir)
		for _, de := range entries {
			data, _ := os.ReadFile(filepath.Join(m.PreUndoBackupDir, de.Name()))
			if string(data) == "USER LATER EDIT" {
				foundCopy = true
			}
		}
	}
	if !foundCopy {
		t.Fatal("expected USER LATER EDIT to be preserved in r1's pre-undo safety copy directory")
	}
}

// #364: A file created by a request and later edited by the user is not removed
// without --force, and --force saves a safety copy before removing it.
func TestBotCmdUndo_NewlyCreatedFileEditedByUserIsProtectedAndCopied_364(t *testing.T) {
	ws := t.TempDir()
	backupRoot := t.TempDir()
	target := filepath.Join(ws, "created.txt")

	execWrite(t, ws, backupRoot, "sess-new", "r1", "created.txt", "agent initial")
	// User adds their own content to the newly created file.
	if err := os.WriteFile(target, []byte("USER ADDED CONTENT"), 0o644); err != nil {
		t.Fatalf("user edit created file: %v", err)
	}

	h := NewBotCommandHandler(nil, nil)
	h.SetTurnBackupRoot(backupRoot)
	sess := session.New("sess-new", "agent-1", "Bot")

	// Plain /undo must refuse to remove the user-edited file.
	reply, err := h.cmdUndo(context.Background(), "", sess)
	if err != nil {
		t.Fatalf("plain undo: %v", err)
	}
	if !strings.Contains(reply.Content, "--force") {
		t.Fatalf("expected conflict reply mentioning --force, got: %s", reply.Content)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "USER ADDED CONTENT" {
		t.Fatalf("newly created file edited by user must stay intact; err=%v content=%q", err, string(got))
	}

	// /undo --force copies USER ADDED CONTENT before removing created.txt.
	if _, err := h.cmdUndo(context.Background(), "--force", sess); err != nil {
		t.Fatalf("undo --force: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("expected created.txt to be removed after --force, stat err=%v", err)
	}

	manifests, err := agenttools.ListSessionTurnBackups(backupRoot, "sess-new")
	if err != nil || len(manifests) != 1 || manifests[0].PreUndoBackupDir == "" {
		t.Fatalf("expected pre-undo backup dir on manifest, got %+v err=%v", manifests, err)
	}
	entries, _ := os.ReadDir(manifests[0].PreUndoBackupDir)
	var copied bool
	for _, de := range entries {
		data, _ := os.ReadFile(filepath.Join(manifests[0].PreUndoBackupDir, de.Name()))
		if string(data) == "USER ADDED CONTENT" {
			copied = true
		}
	}
	if !copied {
		t.Fatal("expected USER ADDED CONTENT to be saved in pre-undo safety copy before removal")
	}
}
