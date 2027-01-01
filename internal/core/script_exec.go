package core

import (
	"bufio"
	"context"
	"fmt"
	"roboticus/internal/osutil"
	"roboticus/internal/security"
	"roboticus/internal/textutil"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var defaultAllowedScriptInterpreters = []string{"sh", "bash", "python3", "node", "ruby", "perl", "pwsh", "gosh"}

// DefaultAllowedScriptInterpreters returns the shared default interpreter allowlist
// used by both the skills runner and manifest-backed plugin scripts.
func DefaultAllowedScriptInterpreters() []string {
	return append([]string(nil), defaultAllowedScriptInterpreters...)
}

// ScriptExecConfig defines the shared execution contract for repository-owned scripts.
type ScriptExecConfig struct {
	RootDir             string
	AllowAbsolutePath   bool
	AllowedInterpreters []string
	MaxOutputBytes      int
	// SandboxEnv has no effect since KOP-313: every script gets the child allowlist.
	SandboxEnv bool
	BaseEnv    map[string]string
	Runner     ProcessRunner
	// Sandbox applies Config.ScriptSandboxApplier (resource limits, and Landlock on Linux) to
	// the default runner. It is a no-op on macOS. An injected Runner is a test fake that spawns
	// no process, so there is nothing to apply. Confine, not Sandbox, is the filesystem boundary.
	Sandbox func(*exec.Cmd)
	// Confine runs the script under security.ConfineCommand: it may write only RootDir, a
	// private TMPDIR and WritableRoots. When confinement is unavailable the script does not
	// run. A plugin script is third-party code, so without this it could write anywhere the
	// daemon user can (KOP-423). Set from sandbox.confine_scripts.
	Confine bool
	// DenyNetwork additionally enforces kernel-level network isolation via
	// security.ConfineCommandNoNetwork (fails closed on unsupported platforms, KOP-85).
	DenyNetwork bool
	// WritableRoots are extra writable roots for a confined script (Config.ScriptWritableRoots).
	WritableRoots  []string
	EnvPassthrough []string
	ProtectedPaths []string
}

// confineScriptCommand is the confinement seam; tests replace it to force the refusal path.
var confineScriptCommand = security.ConfineCommand

// confineScriptCommandNoNetwork is the network-isolated confinement seam (KOP-85).
var confineScriptCommandNoNetwork = security.ConfineCommandNoNetwork

// ScriptExecResult captures the outcome of shared script execution.
type ScriptExecResult struct {
	Stdout     string
	Stderr     string
	ExitCode   int
	DurationMs int64
}

// ExecuteScript runs a script under the shared containment/interpreter/env contract.
func ExecuteScript(ctx context.Context, scriptPath string, args []string, timeout time.Duration, cfg ScriptExecConfig) (*ScriptExecResult, error) {
	resolved, err := resolveScriptPath(scriptPath, cfg.RootDir, cfg.AllowAbsolutePath)
	if err != nil {
		return nil, fmt.Errorf("script path resolution failed: %w", err)
	}

	interpreter, err := checkInterpreter(resolved, cfg.AllowedInterpreters)
	if err != nil {
		return nil, fmt.Errorf("interpreter validation failed: %w", err)
	}

	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = 10 * 1024 * 1024
	}
	if cfg.Runner == nil {
		cfg.Runner = OSProcessRunner{Sandbox: cfg.Sandbox}
	}

	name := interpreter
	execArgs := append([]string{resolved}, args...)
	env := buildScriptEnvironment(cfg.BaseEnv, cfg.EnvPassthrough)

	if cfg.Confine || cfg.DenyNetwork {
		tmp, err := os.MkdirTemp("", "roboticus-script-")
		if err != nil {
			return nil, fmt.Errorf("script confinement: create private TMPDIR: %w", err)
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		// Last value wins in exec, so this overrides any inherited TMPDIR.
		env = append(env, "TMPDIR="+tmp)
		roots := append([]string{cfg.RootDir, tmp}, cfg.WritableRoots...)
		if cfg.DenyNetwork {
			name, execArgs, env, err = confineScriptCommandNoNetwork(name, execArgs, env, roots, cfg.ProtectedPaths)
		} else {
			name, execArgs, env, err = confineScriptCommand(name, execArgs, env, roots, cfg.ProtectedPaths)
		}
		if err != nil {
			return nil, fmt.Errorf("script refused: confinement unavailable (set sandbox.confine_scripts = false to run scripts unconfined): %w", err)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	stdout, stderr, runErr := cfg.Runner.Run(ctx, name, execArgs, filepath.Dir(resolved), env)
	duration := time.Since(start)

	outStr := truncateScriptOutput(string(stdout), cfg.MaxOutputBytes)
	errStr := truncateScriptOutput(string(stderr), cfg.MaxOutputBytes)

	exitCode := 0
	if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			if errStr != "" {
				return nil, fmt.Errorf("script execution failed: %w\nstderr: %s", runErr, errStr)
			}
			return nil, fmt.Errorf("script execution failed: %w", runErr)
		}
	}

	return &ScriptExecResult{
		Stdout:     outStr,
		Stderr:     errStr,
		ExitCode:   exitCode,
		DurationMs: duration.Milliseconds(),
	}, nil
}

func truncateScriptOutput(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return textutil.TruncateBytes(s, maxBytes) + "\n...[truncated]"
}

func resolveScriptPath(requested, rootDir string, allowAbsolute bool) (string, error) {
	if strings.TrimSpace(rootDir) == "" {
		return "", fmt.Errorf("script root directory not configured")
	}

	root, err := filepath.Abs(rootDir)
	if err != nil {
		return "", fmt.Errorf("cannot resolve script root: %w", err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("cannot resolve script root symlinks: %w", err)
	}
	// EvalSymlinks does not expand Windows 8.3 short names, and root and candidate may arrive
	// spelled in different equivalence classes (the root from config, an absolute request from a
	// caller that resolved differently). The containment check below is a string prefix compare,
	// so both sides must be the SAME canonical spelling or a legitimate path reads as an escape.
	root = osutil.CanonicalPath(root)

	var candidate string
	switch {
	case filepath.IsAbs(requested) && !allowAbsolute:
		return "", fmt.Errorf("absolute script paths are not allowed: %s", requested)
	case filepath.IsAbs(requested):
		candidate = requested
	default:
		candidate = filepath.Join(root, requested)
	}

	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("cannot resolve script path: %w", err)
	}
	resolved = osutil.CanonicalPath(resolved)
	if !hasPathPrefix(resolved, root) {
		return "", fmt.Errorf("script path escapes root: %s", requested)
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("script not found: %s", resolved)
	}
	if info.IsDir() {
		return "", fmt.Errorf("script path is a directory: %s", resolved)
	}
	return resolved, nil
}

func checkInterpreter(scriptPath string, allowed []string) (string, error) {
	interpreter := ""

	f, err := os.Open(scriptPath)
	if err == nil {
		scanner := bufio.NewScanner(f)
		if scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "#!") {
				interpreter = parseShebang(line)
			}
		}
		_ = f.Close()
	}

	if interpreter == "" {
		interpreter = inferInterpreterFromExt(scriptPath)
	}
	if interpreter == "" {
		return "", fmt.Errorf("cannot determine interpreter for %s", scriptPath)
	}

	if len(allowed) == 0 {
		allowed = DefaultAllowedScriptInterpreters()
	}
	baseName := filepath.Base(interpreter)
	for _, candidate := range allowed {
		if baseName == candidate || interpreter == candidate {
			return resolveInterpreterAbsolute(interpreter)
		}
	}
	return "", fmt.Errorf("interpreter %q not in allowed list %v", baseName, allowed)
}

func parseShebang(line string) string {
	line = strings.TrimPrefix(line, "#!")
	line = strings.TrimSpace(line)
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return ""
	}
	if filepath.Base(parts[0]) == "env" && len(parts) > 1 {
		return parts[1]
	}
	return parts[0]
}

func inferInterpreterFromExt(path string) string {
	switch filepath.Ext(path) {
	case ".sh":
		return "bash"
	case ".py":
		return "python3"
	case ".rb":
		return "ruby"
	case ".js":
		return "node"
	case ".go":
		return "go"
	default:
		return ""
	}
}

func resolveInterpreterAbsolute(name string) (string, error) {
	if filepath.IsAbs(name) {
		resolved, err := filepath.EvalSymlinks(name)
		if err != nil {
			return "", fmt.Errorf("interpreter not found: %s", name)
		}
		return resolved, nil
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("interpreter %q not found in PATH", name)
	}
	return filepath.Abs(path)
}

// buildScriptEnvironment is the child allowlist plus the listed passthrough, then the plugin's own
// settings. A plugin script is third-party code, so it never gets the daemon's whole environment,
// whatever SandboxEnv says: ROBOTICUS_MASTER_KEY and provider API keys stay in the daemon (KOP-313).
func buildScriptEnvironment(base map[string]string, passthrough []string) []string {
	return appendEnvMap(security.ChildEnv(os.Environ(), passthrough), base)
}

func appendEnvMap(env []string, values map[string]string) []string {
	if len(values) == 0 {
		return env
	}
	for k, v := range values {
		env = append(env, k+"="+v)
	}
	return env
}

func hasPathPrefix(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}
