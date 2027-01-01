package omni

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"roboticus/internal/core"
)

// BuildArgs constructs the llama-omni-server command-line arguments strictly from
// core.ListenOmniConfig plus operator ExtraArgs (no hardcoded non-overridable flags).
func BuildArgs(cfg core.ListenOmniConfig) ([]string, error) {
	modelPath := strings.TrimSpace(cfg.ModelPath)
	if modelPath == "" {
		return nil, fmt.Errorf("listen.omni.model_path is required when auto_start is enabled")
	}
	host, port := parseHostPort(cfg.EffectiveServerURL())
	ctxSize := cfg.ContextSize
	if ctxSize <= 0 {
		ctxSize = 16384
	}
	gpuLayers := cfg.GPULayers
	if gpuLayers <= 0 {
		gpuLayers = 99
	}
	args := []string{
		"-m", modelPath,
		"--host", host,
		"--port", port,
		"-ngl", strconv.Itoa(gpuLayers),
		"-c", strconv.Itoa(ctxSize),
	}
	args = append(args, cfg.ExtraArgs...)
	return args, nil
}

func parseHostPort(rawURL string) (string, string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "127.0.0.1", "19095"
	}
	host := u.Hostname()
	port := u.Port()
	if host == "" {
		host = "127.0.0.1"
	}
	if port == "" {
		port = "19095"
	}
	return host, port
}

// Sidecar supervises a local llama-omni-server process.
type Sidecar struct {
	cfg    core.ListenOmniConfig
	mu     sync.Mutex
	cmd    *exec.Cmd
	cancel context.CancelFunc
}

// NewSidecar creates a Sidecar supervisor for cfg.
func NewSidecar(cfg core.ListenOmniConfig) *Sidecar {
	return &Sidecar{cfg: cfg}
}

// Start launches llama-omni-server and waits until /health returns 200 OK.
func (s *Sidecar) Start(ctx context.Context) error {
	bin := strings.TrimSpace(s.cfg.BinaryPath)
	if bin == "" {
		return fmt.Errorf("listen.omni.binary_path is required when auto_start is enabled")
	}
	args, err := BuildArgs(s.cfg)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, bin, args...)
	if err := cmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("start llama-omni-server: %w", err)
	}
	s.mu.Lock()
	s.cmd = cmd
	s.cancel = cancel
	s.mu.Unlock()

	client := &Client{BaseURL: s.cfg.EffectiveServerURL()}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if err := client.Health(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			s.Stop()
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	s.Stop()
	return fmt.Errorf("llama-omni-server at %s did not become healthy within 60s", s.cfg.EffectiveServerURL())
}

// Stop terminates the supervised llama-omni-server process.
func (s *Sidecar) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	cmd := s.cmd
	s.cancel = nil
	s.cmd = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Wait()
	}
}
