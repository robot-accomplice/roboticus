package updatecmd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

func setupSafeUpdateTestEnv(t *testing.T) (homeDir, execPath, configPath string) {
	t.Helper()
	homeDir = t.TempDir()
	testutil.SetHome(t, homeDir)
	t.Setenv("ROBOTICUS_HOME", homeDir)

	execPath = filepath.Join(homeDir, "bin", "roboticus")
	if err := os.MkdirAll(filepath.Dir(execPath), 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(execPath, []byte("old-binary-v1.0.0"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	configPath = filepath.Join(homeDir, "roboticus.toml")
	if err := os.WriteFile(configPath, []byte(fmt.Sprintf("[database]\npath = %q\n", filepath.Join(homeDir, "roboticus.db"))), 0o600); err != nil {
		t.Fatalf("write fake config: %v", err)
	}

	origExec := updateExecPathFunc
	origEndpoint := updateDaemonEndpointFunc
	origRestart := updateRestartServiceFunc
	origStop := updateStopServiceFunc
	origBinary := updateBinaryFunc
	origDrainWait := updateDrainWait
	origDrainPoll := updateDrainPoll
	origHealthWait := updateHealthWait
	origHealthPoll := updateHealthPoll
	t.Cleanup(func() {
		updateExecPathFunc = origExec
		updateDaemonEndpointFunc = origEndpoint
		updateRestartServiceFunc = origRestart
		updateStopServiceFunc = origStop
		updateBinaryFunc = origBinary
		updateDrainWait = origDrainWait
		updateDrainPoll = origDrainPoll
		updateHealthWait = origHealthWait
		updateHealthPoll = origHealthPoll
	})
	updateExecPathFunc = func() (string, error) { return execPath, nil }
	updateDrainWait = 120 * time.Millisecond
	updateDrainPoll = 20 * time.Millisecond
	updateHealthWait = 120 * time.Millisecond
	updateHealthPoll = 20 * time.Millisecond
	return homeDir, execPath, configPath
}

func TestSafeUpdate_DrainTimeoutAbortsBeforeSwap(t *testing.T) {
	_, execPath, configPath := setupSafeUpdateTestEnv(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/inflight" {
			_ = json.NewEncoder(w).Encode(inflightResponse{
				Count: 1,
				Turns: []inflightTurnSummary{{TurnID: "turn-abc", SessionID: "sess-1", State: "thinking", ElapsedMs: 4200}},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	updateDaemonEndpointFunc = func(string) (string, string) { return srv.URL, "" }
	swapCalled := false
	updateBinaryFunc = func(context.Context, LatestRelease, bool) error {
		swapCalled = true
		return nil
	}

	err := runSafeBinarySwap(
		context.Background(),
		updateAllOptions{CurrentVersion: "1.0.0", Yes: true},
		LatestRelease{TagName: "v1.1.0"},
		configPath,
		"1.1.0",
	)
	if err == nil {
		t.Fatalf("expected drain timeout error, got nil")
	}
	if !strings.Contains(err.Error(), "turn-abc") || !strings.Contains(err.Error(), "aborting update before swap") {
		t.Fatalf("expected error naming running turn and aborting before swap, got: %v", err)
	}
	if swapCalled {
		t.Fatalf("binary swap must NOT run when drain times out")
	}
	data, _ := os.ReadFile(execPath)
	if string(data) != "old-binary-v1.0.0" {
		t.Fatalf("binary modified despite drain abort: %q", string(data))
	}
}

func TestSafeUpdate_FailedHealthGateRestoresPrevBinaryAndSnapshot(t *testing.T) {
	homeDir, execPath, configPath := setupSafeUpdateTestEnv(t)

	// Seed a real SQLite DB so the pre-update verified snapshot runs and records PreSchemaVer.
	dbPath := filepath.Join(homeDir, "roboticus.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	preVer, err := store.CurrentSchemaVersion()
	if err != nil {
		t.Fatalf("CurrentSchemaVersion: %v", err)
	}
	_ = store.Close()

	// Daemon reports 0 in-flight turns; after first restart (new binary) /health reports unhealthy;
	// after second restart (rollback binary) /health reports ok with version 1.0.0.
	var restartCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/inflight":
			_ = json.NewEncoder(w).Encode(inflightResponse{Count: 0})
		case "/health":
			if restartCount.Load() == 1 {
				_ = json.NewEncoder(w).Encode(healthGateResponse{Status: "unhealthy", Version: "1.1.0", DegradedReason: "store failed"})
				return
			}
			_ = json.NewEncoder(w).Encode(healthGateResponse{Status: "ok", Version: "1.0.0"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	updateDaemonEndpointFunc = func(string) (string, string) { return srv.URL, "" }
	updateRestartServiceFunc = func(context.Context, string) error {
		restartCount.Add(1)
		return nil
	}
	stopCalled := false
	updateStopServiceFunc = func(context.Context, string) error {
		stopCalled = true
		return nil
	}
	// Simulate binary swap writing new binary AND simulating a migration bumping schema_version.
	updateBinaryFunc = func(context.Context, LatestRelease, bool) error {
		if err := os.WriteFile(execPath, []byte("new-broken-binary-v1.1.0"), 0o755); err != nil {
			return err
		}
		rawDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			return err
		}
		defer func() { _ = rawDB.Close() }()
		_, err = rawDB.Exec(`INSERT INTO schema_version(version) VALUES (?)`, preVer+1)
		return err
	}

	err = runSafeBinarySwap(
		context.Background(),
		updateAllOptions{CurrentVersion: "1.0.0", Yes: true},
		LatestRelease{TagName: "v1.1.0"},
		configPath,
		"1.1.0",
	)
	if err == nil || !strings.Contains(err.Error(), "rolled back to 1.0.0") {
		t.Fatalf("expected health gate rollback error, got: %v", err)
	}
	if stopCalled {
		t.Fatalf("service should remain running after successful rollback verification")
	}

	// Verify roboticus binary was restored to old-binary-v1.0.0.
	gotBin, err := os.ReadFile(execPath)
	if err != nil {
		t.Fatalf("read restored binary: %v", err)
	}
	if string(gotBin) != "old-binary-v1.0.0" {
		t.Fatalf("restored binary = %q, want %q", string(gotBin), "old-binary-v1.0.0")
	}

	// Verify DB was restored back to preVer (migration undone via snapshot).
	restoredStore, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen restored DB: %v", err)
	}
	defer func() { _ = restoredStore.Close() }()
	gotVer, err := restoredStore.CurrentSchemaVersion()
	if err != nil {
		t.Fatalf("restored CurrentSchemaVersion: %v", err)
	}
	if gotVer != preVer {
		t.Fatalf("restored schema version = %d, want %d", gotVer, preVer)
	}
}

func TestSafeUpdate_DryRunChangesNothing(t *testing.T) {
	_, execPath, configPath := setupSafeUpdateTestEnv(t)

	var out strings.Builder
	printDryRunPlan(&out, updateAllOptions{CurrentVersion: "1.0.0", DryRun: true}, LatestRelease{TagName: "v1.1.0"}, false, configPath)
	if !strings.Contains(out.String(), "Dry run:") || !strings.Contains(out.String(), "1.0.0 -> 1.1.0") {
		t.Fatalf("unexpected dry-run output:\n%s", out.String())
	}
	if _, err := os.Stat(execPath + ".prev"); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create .prev binary")
	}
	if _, err := os.Stat(rollbackRecordPath()); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create rollback record")
	}
}

func TestFetchInFlightTurns_NotFoundTreatedAsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	turns, reachable, err := fetchInFlightTurns(context.Background(), srv.URL, "")
	if err != nil {
		t.Fatalf("expected nil error on 404 from older daemon, got: %v", err)
	}
	if reachable {
		t.Fatalf("expected reachable=false on 404 from older daemon")
	}
	if len(turns) != 0 {
		t.Fatalf("expected 0 turns, got %d", len(turns))
	}
}
