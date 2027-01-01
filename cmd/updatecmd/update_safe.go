package updatecmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

const (
	// updateDrainTimeout bounds how long roboticus update waits for in-flight turns to finish
	// before aborting the binary swap (KOP-319).
	updateDrainTimeout      = 60 * time.Second
	updateDrainPollInterval = 1 * time.Second

	// updateHealthGateTimeout bounds how long roboticus update waits for the restarted daemon
	// to pass /health (which probes Store.Ready and reports the running version).
	updateHealthGateTimeout  = 30 * time.Second
	updateHealthPollInterval = 1 * time.Second

	updateRollbackFileName = "update-rollback.json"
)

type updateAllOptions struct {
	CurrentVersion string
	PinnedVersion  string
	Yes            bool
	RefreshConfig  bool
	DryRun         bool
	ForceDrain     bool
}

type updateRollbackRecord struct {
	PreviousVersion string `json:"previous_version"`
	TargetVersion   string `json:"target_version"`
	ExecPath        string `json:"exec_path"`
	PrevBinaryPath  string `json:"prev_binary_path"`
	DBPath          string `json:"db_path,omitempty"`
	DBSnapshotPath  string `json:"db_snapshot_path,omitempty"`
	PreSchemaVer    int    `json:"pre_schema_version,omitempty"`
	CreatedAt       string `json:"created_at"`
}

type inflightTurnSummary struct {
	TurnID    string `json:"turn_id"`
	SessionID string `json:"session_id"`
	State     string `json:"state"`
	ElapsedMs int64  `json:"elapsed_ms"`
}

type inflightResponse struct {
	Count int                   `json:"count"`
	Turns []inflightTurnSummary `json:"turns"`
}

type healthGateResponse struct {
	Status         string `json:"status"`
	Version        string `json:"version"`
	DegradedReason string `json:"degraded_reason"`
}

// Package-level seams for deterministic unit tests (swapped with t.Cleanup).
var (
	updateExecPathFunc       = resolveCurrentExecPath
	updateDaemonEndpointFunc = daemonEndpointFromConfig
	updateRestartServiceFunc = restartInstalledService
	updateStopServiceFunc    = stopInstalledService
	updateDrainWait          = updateDrainTimeout
	updateDrainPoll          = updateDrainPollInterval
	updateHealthWait         = updateHealthGateTimeout
	updateHealthPoll         = updateHealthPollInterval
	updateProbeHTTPClient    = &http.Client{Timeout: 5 * time.Second}
)

func logUpdateStep(step, result, fromVer, toVer, detail string) {
	ev := log.Info().
		Str("event", "update_step").
		Str("step", step).
		Str("result", result).
		Str("from_version", fromVer).
		Str("to_version", toVer)
	if detail != "" {
		ev = ev.Str("detail", detail)
	}
	ev.Msg("update step")
}

func resolveCurrentExecPath() (string, error) {
	execPath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("determine executable path: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(execPath)
	if err != nil {
		return "", fmt.Errorf("resolve executable path: %w", err)
	}
	return resolved, nil
}

func rollbackRecordPath() string {
	return filepath.Join(koposHome(), updateRollbackFileName)
}

func saveRollbackRecord(rec updateRollbackRecord) error {
	path := rollbackRecordPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create rollback record dir: %w", err)
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal rollback record: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write rollback record: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("commit rollback record: %w", err)
	}
	return nil
}

func loadRollbackRecord() (updateRollbackRecord, error) {
	data, err := os.ReadFile(rollbackRecordPath())
	if err != nil {
		return updateRollbackRecord{}, fmt.Errorf("read rollback record %s: %w", rollbackRecordPath(), err)
	}
	var rec updateRollbackRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return updateRollbackRecord{}, fmt.Errorf("parse rollback record: %w", err)
	}
	return rec, nil
}

func daemonEndpointFromConfig(configPath string) (baseURL, apiKey string) {
	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		return fmt.Sprintf("http://127.0.0.1:%d", core.DefaultServerPort), ""
	}
	host := strings.TrimSpace(cfg.Server.Bind)
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	port := cfg.Server.Port
	if port <= 0 {
		port = core.DefaultServerPort
	}
	return fmt.Sprintf("http://%s:%d", host, port), cfg.Server.APIKey
}

func resolveDatabasePathFromConfig(configPath string) string {
	cfg, err := core.LoadConfigFromFile(configPath)
	if err == nil && strings.TrimSpace(cfg.Database.Path) != "" {
		return cfg.Database.Path
	}
	return filepath.Join(koposHome(), "roboticus.db")
}

// takePreUpdateDBSnapshot takes a verified SQLite backup of the configured database before
// swapping the binary. If the database file does not exist yet (fresh/test home), it is a
// no-op rather than creating an empty database.
func takePreUpdateDBSnapshot(ctx context.Context, configPath string) (dbPath, snapshotPath string, schemaVer int, err error) {
	dbPath = resolveDatabasePathFromConfig(configPath)
	if _, statErr := os.Stat(dbPath); errors.Is(statErr, os.ErrNotExist) {
		return dbPath, "", 0, nil
	}
	store, err := db.Open(dbPath)
	if err != nil {
		return dbPath, "", 0, fmt.Errorf("open database for pre-update snapshot: %w", err)
	}
	defer func() { _ = store.Close() }()

	schemaVer, err = store.CurrentSchemaVersion()
	if err != nil {
		return dbPath, "", 0, fmt.Errorf("read pre-update schema version: %w", err)
	}
	report, err := store.CreateVerifiedBackup(ctx, db.DatabaseBackupOptions{
		Reason:        "pre-update",
		MaxCount:      10,
		RetentionDays: 30,
	})
	if err != nil {
		return dbPath, "", schemaVer, fmt.Errorf("create verified pre-update database snapshot: %w", err)
	}
	return dbPath, report.Path, schemaVer, nil
}

// backupCurrentBinary copies the running executable to <execPath>.prev (roboticus.prev)
// so failed updates or manual rollbacks can restore it.
func backupCurrentBinary(execPath string) (string, error) {
	prevPath := execPath + ".prev"
	tmpPath := prevPath + ".tmp"
	if err := copyFile(execPath, tmpPath); err != nil {
		return "", fmt.Errorf("copy current binary to %s: %w", prevPath, err)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("chmod %s: %w", prevPath, err)
	}
	if err := os.Rename(tmpPath, prevPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("install previous binary backup %s: %w", prevPath, err)
	}
	return prevPath, nil
}

// drainRunningTurns polls GET /inflight until no turns remain or timeout elapses.
// Returns daemonRunning=false when no daemon is reachable at baseURL.
func drainRunningTurns(ctx context.Context, baseURL, apiKey string, forceDrain bool, timeout, poll time.Duration) (bool, error) {
	if strings.TrimSpace(baseURL) == "" {
		return false, nil
	}
	deadline := time.Now().Add(timeout)
	for {
		turns, reachable, err := fetchInFlightTurns(ctx, baseURL, apiKey)
		if !reachable {
			return false, nil
		}
		if err != nil {
			return true, fmt.Errorf("query in-flight turns: %w", err)
		}
		if len(turns) == 0 {
			return true, nil
		}
		if forceDrain {
			cmdutil.PrintWarn("Proceeding despite %d in-flight turn(s) because --force-drain was set", len(turns))
			return true, nil
		}
		if time.Now().After(deadline) {
			return true, fmt.Errorf("drain timed out after %s with %d running turn(s): %s (aborting update before swap; pass --force-drain to override)",
				timeout, len(turns), formatRunningTurns(turns))
		}
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-time.After(poll):
		}
	}
}

func fetchInFlightTurns(ctx context.Context, baseURL, apiKey string) ([]inflightTurnSummary, bool, error) {
	endpoint := strings.TrimRight(baseURL, "/") + "/inflight"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, false, err
	}
	if apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
	}
	resp, err := updateProbeHTTPClient.Do(req)
	if err != nil {
		return nil, false, nil
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		// Older daemons predating the /inflight operational probe return 404;
		// treat as probe-unavailable so upgrades from older releases proceed.
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, true, fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, endpoint, strings.TrimSpace(string(body)))
	}
	var payload inflightResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, true, fmt.Errorf("decode inflight response: %w", err)
	}
	return payload.Turns, true, nil
}

func formatRunningTurns(turns []inflightTurnSummary) string {
	parts := make([]string, 0, len(turns))
	for _, t := range turns {
		parts = append(parts, fmt.Sprintf("turn=%s session=%s state=%s", t.TurnID, t.SessionID, t.State))
	}
	return strings.Join(parts, "; ")
}

// verifyPostUpdateHealth polls /health until the daemon reports healthy/serving with the
// expected version (when non-empty and not "dev"), or timeout expires.
func verifyPostUpdateHealth(ctx context.Context, baseURL, apiKey, expectedVersion string, timeout, poll time.Duration) error {
	endpoint := strings.TrimRight(baseURL, "/") + "/health"
	wantVer := normalizeVersion(expectedVersion)
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		err := probeHealthOnce(ctx, endpoint, apiKey, wantVer)
		if err == nil {
			return nil
		}
		lastErr = err
		if time.Now().After(deadline) {
			return fmt.Errorf("post-update health gate failed after %s: %w", timeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

func probeHealthOnce(ctx context.Context, endpoint, apiKey, wantVer string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	if apiKey != "" {
		req.Header.Set("x-api-key", apiKey)
	}
	resp, err := updateProbeHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health endpoint returned HTTP %d", resp.StatusCode)
	}
	var h healthGateResponse
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return fmt.Errorf("decode health response: %w", err)
	}
	status := strings.ToLower(strings.TrimSpace(h.Status))
	if status == "unhealthy" || status == "down" || status == "error" || strings.Contains(strings.ToLower(h.DegradedReason), "store") {
		return fmt.Errorf("daemon unhealthy (status=%q reason=%q)", h.Status, h.DegradedReason)
	}
	if wantVer != "" && wantVer != "dev" {
		gotVer := normalizeVersion(h.Version)
		if gotVer != wantVer {
			return fmt.Errorf("health version mismatch: got %q, want %q", h.Version, wantVer)
		}
	}
	return nil
}

func restartInstalledService(ctx context.Context, execPath string) error {
	cmd := exec.CommandContext(ctx, execPath, "service", "restart")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("service restart failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func stopInstalledService(ctx context.Context, execPath string) error {
	cmd := exec.CommandContext(ctx, execPath, "service", "stop")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("service stop failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}
