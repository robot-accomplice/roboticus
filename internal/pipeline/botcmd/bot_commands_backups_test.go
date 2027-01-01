package botcmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/session"
)

func TestBotCommands_BackupsAndUndoRestoreExactOriginalBytes(t *testing.T) {
	ws := t.TempDir()
	backupRoot := filepath.Join(t.TempDir(), "turn-backups")
	mainPath := filepath.Join(ws, "main.go")
	orig := "package main\nfunc main() { println(\"ORIGINAL\") }\n"
	if err := os.WriteFile(mainPath, []byte(orig), 0o644); err != nil {
		t.Fatalf("seed main.go: %v", err)
	}

	sess := session.New("sess-undo", "agent-1", "TestBot")
	sess.Workspace = ws
	sess.AllowedPaths = []string{ws}

	writeTool := &agenttools.WriteFileTool{}

	// Request 1 modifies main.go -> FIRST EDIT.
	l1 := agenttools.NewTurnFileBackupLedgerForRequest(backupRoot, sess.ID, "turn-1")
	tctx1 := &agenttools.Context{Workspace: ws, AllowedPaths: []string{ws}, FileBackups: l1}
	if _, err := writeTool.Execute(context.Background(), `{"path":"./main.go","content":"FIRST EDIT"}`, tctx1); err != nil {
		t.Fatalf("request 1 write: %v", err)
	}

	// Request 2 modifies main.go -> SECOND EDIT.
	l2 := agenttools.NewTurnFileBackupLedgerForRequest(backupRoot, sess.ID, "turn-2")
	tctx2 := &agenttools.Context{Workspace: ws, AllowedPaths: []string{ws}, FileBackups: l2}
	if _, err := writeTool.Execute(context.Background(), `{"path":"./main.go","content":"SECOND EDIT"}`, tctx2); err != nil {
		t.Fatalf("request 2 write: %v", err)
	}

	h := NewBotCommandHandler(nil, nil)
	h.SetTurnBackupRoot(backupRoot)

	// /backups lists both requests.
	listReply, handled := h.TryHandle(context.Background(), "/backups", sess)
	if !handled || listReply == nil {
		t.Fatal("expected /backups to be handled")
	}
	if !strings.Contains(listReply.Content, "turn-1") || !strings.Contains(listReply.Content, "turn-2") {
		t.Fatalf("/backups output missing requests: %s", listReply.Content)
	}

	// /undo restores latest (turn-2 -> FIRST EDIT).
	undoLatest, handled := h.TryHandle(context.Background(), "/undo", sess)
	if !handled || undoLatest == nil {
		t.Fatal("expected /undo to be handled")
	}
	got, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read after /undo: %v", err)
	}
	if string(got) != "FIRST EDIT" {
		t.Fatalf("after /undo latest: got %q, want FIRST EDIT", string(got))
	}

	// /undo turn-1 restores the exact ORIGINAL bytes.
	undoFirst, handled := h.TryHandle(context.Background(), "/undo turn-1", sess)
	if !handled || undoFirst == nil {
		t.Fatal("expected /undo turn-1 to be handled")
	}
	got, err = os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read after /undo turn-1: %v", err)
	}
	if string(got) != orig {
		t.Fatalf("after /undo turn-1: got %q, want %q", string(got), orig)
	}
}
