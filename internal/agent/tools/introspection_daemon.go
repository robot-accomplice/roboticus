package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"roboticus/internal/core"
)

// GetDaemonStatusTool lets the agent inspect live daemon runtime status:
// PID, uptime, version, Go runtime, active config path, database path, API
// listen address, and local chat host backend (read-only, KOP-73).
type GetDaemonStatusTool struct {
	version        string
	startTime      time.Time
	fallbackCfg    *core.Config
	cfgHolder      *core.ConfigHolder
	configPath     string
	chatHostGetter func() string
}

// NewGetDaemonStatusTool creates a read-only daemon status tool.
func NewGetDaemonStatusTool(version string, fallback *core.Config, holder *core.ConfigHolder) *GetDaemonStatusTool {
	return &GetDaemonStatusTool{
		version:     strings.TrimSpace(version),
		startTime:   time.Now(),
		fallbackCfg: fallback,
		cfgHolder:   holder,
	}
}

// SetConfigHolder attaches the live atomic ConfigHolder after boot wiring.
func (t *GetDaemonStatusTool) SetConfigHolder(h *core.ConfigHolder) { t.cfgHolder = h }

// SetChatHostBackendGetter attaches a callback returning the active local chat host backend.
func (t *GetDaemonStatusTool) SetChatHostBackendGetter(fn func() string) { t.chatHostGetter = fn }

func (t *GetDaemonStatusTool) Name() string { return "get_daemon_status" }

func (t *GetDaemonStatusTool) Risk() RiskLevel { return RiskSafe }

// ParallelSafe opts this read-only tool into concurrent execution within one model response.
func (t *GetDaemonStatusTool) ParallelSafe() bool { return true }

func (t *GetDaemonStatusTool) Description() string {
	return "Inspect live daemon runtime status (read-only): PID, uptime, version, config path, database path, HTTP listen address, and local chat host backend. Takes no arguments."
}

func (t *GetDaemonStatusTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}

func (t *GetDaemonStatusTool) currentConfig() *core.Config {
	if t.cfgHolder != nil {
		if cur := t.cfgHolder.Current(); cur != nil {
			return cur
		}
	}
	return t.fallbackCfg
}

func (t *GetDaemonStatusTool) effectiveConfigPath() string {
	if strings.TrimSpace(t.configPath) != "" {
		return t.configPath
	}
	return core.ConfigFilePath()
}

func (t *GetDaemonStatusTool) Execute(_ context.Context, _ string, _ *Context) (*Result, error) {
	uptime := time.Since(t.startTime).Truncate(time.Second)
	ver := t.version
	if ver == "" {
		ver = "dev"
	}

	var b strings.Builder
	b.WriteString("Status: running\n")
	fmt.Fprintf(&b, "Version: %s\n", ver)
	fmt.Fprintf(&b, "PID: %d\n", os.Getpid())
	fmt.Fprintf(&b, "Uptime: %s\n", uptime)
	fmt.Fprintf(&b, "Runtime: %s (%s/%s, goroutines=%d)\n", runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumGoroutine())
	fmt.Fprintf(&b, "Config path: %s\n", t.effectiveConfigPath())

	if cfg := t.currentConfig(); cfg != nil {
		bind := strings.TrimSpace(cfg.Server.Bind)
		if bind == "" {
			bind = "127.0.0.1"
		}
		if cfg.Server.Port > 0 {
			fmt.Fprintf(&b, "Listen address: %s:%d\n", bind, cfg.Server.Port)
		}
		if dbPath := strings.TrimSpace(cfg.Database.Path); dbPath != "" {
			fmt.Fprintf(&b, "Database path: %s\n", dbPath)
		}
	}

	if t.chatHostGetter != nil {
		if backend := strings.TrimSpace(t.chatHostGetter()); backend != "" {
			fmt.Fprintf(&b, "Local chat host backend: %s\n", backend)
		}
	}

	return &Result{
		Output: strings.TrimRight(b.String(), "\n"),
		Source: "builtin",
	}, nil
}
