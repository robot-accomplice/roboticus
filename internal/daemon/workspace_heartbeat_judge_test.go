package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// The maintenance heartbeat must never call the model to judge workspace files. On the local
// instance (2026-12-05) it sent the same orphan vault note to the judge every minute: 317 requests,
// 0 verdicts. Each one timed out at 6 s, and a timeout is not a verdict, so nothing was cached and
// the next heartbeat sent it again. Every request took the one local model slot from user turns.
// The judge stays for `roboticus mechanic`, which the operator runs by hand.
func TestHeartbeatWorkspacePassSendsNoModelRequest(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"classification\":\"working_file\",\"confidence\":0.9}"}}]}`))
	}))
	defer srv.Close()

	svc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "local", URL: srv.URL, Format: llm.FormatOpenAI, IsLocal: true}},
		Primary:   "local/judge-model",
	}, testutil.TempStore(t))
	if err != nil {
		t.Fatalf("llm: %v", err)
	}
	defer svc.Drain(5 * time.Second)

	// A stale vault note that no other note links to: the judge's orphan-note candidate.
	workspace, vault := t.TempDir(), t.TempDir()
	note := filepath.Join(vault, "Orphan.md")
	if err := os.WriteFile(note, []byte("# Orphan\nnothing links here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(note, old, old); err != nil {
		t.Fatal(err)
	}

	cfg := &core.Config{}
	cfg.Models.Primary = "local/judge-model"
	cfg.Agent.Workspace = workspace
	cfg.Obsidian.VaultPath = vault
	d := &Daemon{cfg: cfg, llm: svc}

	d.reportWorkspaceDetritusAvailable(context.Background())
	if n := requests.Load(); n != 0 {
		t.Fatalf("the heartbeat workspace pass sent %d model request(s); it must send none", n)
	}
}
