package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// TestScriptSandboxApplierGatedOnEnabled pins the operator's switch: sandboxing off
// means no hook at all (an unconfined child, matching every other spawn site), on
// means a hook is installed. Scripts must not confine on their own schedule.
func TestScriptSandboxApplierGatedOnEnabled(t *testing.T) {
	cfg := &Config{}
	cfg.Sandbox.Enabled = false
	if cfg.ScriptSandboxApplier() != nil {
		t.Error("ScriptSandboxApplier() must be nil when sandboxing is disabled")
	}

	cfg.Sandbox.Enabled = true
	if cfg.ScriptSandboxApplier() == nil {
		t.Error("ScriptSandboxApplier() must install a hook when sandboxing is enabled")
	}
}

// TestScriptSandboxConfigMemoryCeiling pins WHY skills.script_max_memory_bytes exists:
// it is the operator's PER-SCRIPT ceiling, so it must beat the daemon-wide sandbox
// ceiling for script children. This knob was configured and defaulted (256 MiB) but
// read by nothing before scripts were confined; if this test fails, it is inert again.
func TestScriptSandboxConfigMemoryCeiling(t *testing.T) {
	cfg := &Config{}
	cfg.Sandbox.Enabled = true
	cfg.Sandbox.MaxMemoryBytes = 1 << 30 // daemon-wide 1 GiB
	cfg.Skills.ScriptMaxMemoryBytes = 256 << 20

	if got := cfg.ScriptSandboxConfig().MaxMemoryBytes; got != 256<<20 {
		t.Errorf("script ceiling must override the daemon-wide one: got %d, want %d", got, 256<<20)
	}

	// 0 = auto: fall back to the daemon-wide ceiling rather than confining to nothing.
	cfg.Skills.ScriptMaxMemoryBytes = 0
	if got := cfg.ScriptSandboxConfig().MaxMemoryBytes; got != 1<<30 {
		t.Errorf("unset script ceiling must inherit the daemon-wide one: got %d, want %d", got, 1<<30)
	}
}

// TestOSProcessRunnerAppliesSandbox proves the runner confines the child it builds.
// Run is the only place an exec.Cmd exists, so if the hook is not invoked here it is
// invoked nowhere.
func TestOSProcessRunnerAppliesSandbox(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell interpreter")
	}
	applied := false
	r := OSProcessRunner{Sandbox: func(*exec.Cmd) { applied = true }}

	if _, _, err := r.Run(context.Background(), "/bin/echo", []string{"hi"}, t.TempDir(), nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !applied {
		t.Fatal("OSProcessRunner must apply its sandbox hook before starting the child")
	}
}

// TestExecuteScriptConfinesScriptChild is the C2 regression test.
//
// ExecuteScript builds its child through ProcessRunner rather than the proc seam, so it
// never reached SandboxApplier: an operator who turned sandboxing ON got confinement for
// the MCP/browser/embedder children and silently NOT for plugin scripts — the highest-risk
// child of all, being arbitrary repo-owned code under an interpreter. If this test fails,
// that silent hole is back open.
func TestExecuteScriptConfinesScriptChild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell interpreter")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "hello.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}

	confined := false
	_, err := ExecuteScript(context.Background(), script, nil, 10*time.Second, ScriptExecConfig{
		RootDir:             dir,
		AllowAbsolutePath:   true,
		AllowedInterpreters: []string{"sh"},
		Sandbox:             func(*exec.Cmd) { confined = true },
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !confined {
		t.Fatal("ExecuteScript must confine the script child with the configured sandbox hook")
	}
}

// TestScriptSandboxConfig_HonorsTheOperatorsScriptWorkspace pins skills.workspace_dir, which had
// ZERO readers: an operator could point scripts at a scratch directory and the confinement still
// granted them the whole instance dir. A knob the operator sets must change something.
func TestScriptSandboxConfig_HonorsTheOperatorsScriptWorkspace(t *testing.T) {
	cfg := &Config{}
	cfg.Sandbox.Enabled = true
	cfg.Skills.WorkspaceDir = "/tmp/script-scratch"

	if got := cfg.ScriptSandboxConfig().WorkspaceDir; got != "/tmp/script-scratch" {
		t.Errorf("scripts must be confined to the operator's configured workspace: got %q", got)
	}

	// Unset falls back to the instance dir rather than confining scripts to nothing.
	cfg.Skills.WorkspaceDir = "   "
	if got := cfg.ScriptSandboxConfig().WorkspaceDir; got != InstanceDir(cfg) {
		t.Errorf("an unset script workspace must inherit the instance dir, got %q", got)
	}
}
