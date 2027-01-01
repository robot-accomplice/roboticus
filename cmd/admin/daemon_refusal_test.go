package admin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/core"
	"roboticus/internal/daemoncontrol"
	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// refusingDaemon answers every request with 401, as a daemon with server.api_key set does
// for a caller that presents no key. It is a RUNNING daemon, not a down one.
func refusingDaemon(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"missing API key"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	testhelp.SetViper(t, "gateway.url", srv.URL)
}

func seededDB(t *testing.T) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	store, err := db.Open(path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	sid := testutil.SeedSession(t, store, "agent", "scope")
	testutil.SeedMessage(t, store, sid, "user", "keep me")
	_ = store.Close()
	return path, sid
}

func messageCount(t *testing.T, path string) int {
	t.Helper()
	store, err := db.Open(path)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer func() { _ = store.Close() }()
	var n int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM session_messages`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// KOP-202 defect: reset treated a 401 from a running daemon as "daemon down" and truncated
// the live database from a second process. A refusal must abort with the data intact.
func TestReset_DaemonRefusalAbortsWithoutLocalWrite(t *testing.T) {
	refusingDaemon(t)
	path, _ := seededDB(t)
	testhelp.SetViper(t, "database.path", path)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString("YES\n")
	_ = w.Close()
	old := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = old })

	resetCmd.SetContext(t.Context())
	err = resetCmd.RunE(resetCmd, nil)
	if !errors.Is(err, daemoncontrol.ErrRefused) {
		t.Fatalf("reset err = %v, want ErrRefused", err)
	}
	if got := messageCount(t, path); got != 1 {
		t.Fatalf("session_messages = %d after a refused reset, want 1: reset wrote the live DB", got)
	}
}

// Same defect in mechanic --repair: a refusal must not run the local repair routine.
func TestConsolidatedMaintenance_DaemonRefusalRunsNoLocalRepair(t *testing.T) {
	refusingDaemon(t)
	path, _ := seededDB(t)
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	report := map[string]any{}
	routed, local, err := runConsolidatedMaintenance(t.Context(), store, core.DefaultConfig(), report, true)
	if !errors.Is(err, daemoncontrol.ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
	if routed || local != nil {
		t.Fatalf("routed=%v local=%v: a refused repair must run neither path", routed, local)
	}
	if m, _ := report["maintenance"].(map[string]any); m["status"] != "refused" {
		t.Fatalf("report maintenance = %v, want status refused", report["maintenance"])
	}
}
