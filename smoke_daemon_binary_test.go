package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestSmoke_RealDaemonBinaryStartsAndServesHealth verifies KOP-446:
// compiles the real roboticus binary, launches `roboticus serve` against an isolated
// temp home and free loopback port, and verifies it serves GET /health.
func TestSmoke_RealDaemonBinaryStartsAndServesHealth(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real-binary daemon smoke test in -short mode")
	}

	tmp := t.TempDir()
	binPath := filepath.Join(tmp, "roboticus")
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	build := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build roboticus binary: %v\n%s", err, string(out))
	}

	// Reserve a free loopback port and close the listener before launching serve.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	cfgPath := filepath.Join(tmp, "roboticus.toml")
	cfgBody := fmt.Sprintf(`[server]
bind = "127.0.0.1"
port = %d

[database]
path = %q

[agent]
workspace = %q

[heartbeat]
interval_seconds = 0
memory_interval_seconds = 0
maintenance_interval_seconds = 0
`, port, filepath.Join(tmp, "state.db"), filepath.Join(tmp, "workspace"))
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, binPath, "serve", "--config", cfgPath)
	cmd.Env = append(os.Environ(),
		"HOME="+tmp,
		"ROBOTICUS_HOME="+tmp,
	)
	logPath := filepath.Join(tmp, "daemon.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		cancel()
		t.Fatalf("create daemon log: %v", err)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	if err := cmd.Start(); err != nil {
		cancel()
		_ = logFile.Close()
		t.Fatalf("start roboticus serve: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
		_ = logFile.Close()
	})

	healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(healthURL)
		if err != nil {
			lastErr = err
			time.Sleep(200 * time.Millisecond)
			continue
		}
		var payload struct {
			Status string `json:"status"`
		}
		decErr := json.NewDecoder(resp.Body).Decode(&payload)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK && decErr == nil && payload.Status != "" {
			return
		}
		lastErr = fmt.Errorf("status=%d payload=%+v decErr=%v", resp.StatusCode, payload, decErr)
		time.Sleep(200 * time.Millisecond)
	}

	logs, _ := os.ReadFile(logPath)
	t.Fatalf("real daemon binary did not become healthy at %s within 30s (lastErr=%v)\nlogs:\n%s",
		healthURL, lastErr, string(logs))
}
