// Code organization: test file split by responsibility (~500-line cap).
package daemon

import (
	"context"
	"roboticus/internal/agent"
	"roboticus/internal/agent/skills"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Uninstall / Control exercise
// ---------------------------------------------------------------------------

func TestUninstall_DoesNotOpenDB(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS LaunchAgent uninstall path only")
	}
	testutil.SetHome(t, t.TempDir())
	origRunLaunchctl := runLaunchctl
	runLaunchctl = func(args ...string) error { return nil }
	t.Cleanup(func() { runLaunchctl = origRunLaunchctl })

	cfg := core.DefaultConfig()
	cfg.Database.Path = "/nonexistent/deep/path/db.sqlite"
	err := Uninstall(&cfg)
	if err != nil {
		t.Fatalf("uninstall must not open or validate the agent DB: %v", err)
	}
}

func TestControl_InvalidDB(t *testing.T) {
	testutil.SetHome(t, t.TempDir())
	notDir := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(notDir, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("seed invalid database parent: %v", err)
	}
	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(notDir, "db.sqlite")
	err := Control(&cfg, "start")
	if err == nil {
		t.Error("should fail with invalid DB")
	}
}

// ---------------------------------------------------------------------------
// handleInbound (via Start/Stop integration)
// ---------------------------------------------------------------------------

func TestDaemon_RunWithSignalChannel(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/signal.db"
	cfg.Channels.Signal = &core.SignalConfig{Enabled: true, PhoneNumber: "+1234567890"}

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	err = d.Start(nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	// Brief run to exercise the signal poller startup path.
	time.Sleep(50 * time.Millisecond)

	err = d.Stop(nil)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestDaemon_RunWithEmailChannel(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/email.db"
	cfg.Channels.Email = &core.EmailConfig{Enabled: true, FromAddress: "bot@example.com"}

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}

	err = d.Start(nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	time.Sleep(50 * time.Millisecond)

	err = d.Stop(nil)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
}

// ---------------------------------------------------------------------------
// executeToolChain edge cases
// ---------------------------------------------------------------------------

func TestExecuteToolChain_NilToolsRegistry(t *testing.T) {
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name: "no-tools",
			ToolChain: []skills.ToolChainStep{
				{ToolName: "echo"},
			},
		},
	}

	a := &skillAdapter{tools: nil}
	sess := session.New("s1", "a1", "Bot")

	result := a.executeToolChain(context.Background(), sess, skill, "input")
	if result != nil {
		t.Error("expected nil when tools registry is nil")
	}
}

func TestExecuteToolChain_EmptyChain(t *testing.T) {
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name:      "empty",
			ToolChain: []skills.ToolChainStep{},
		},
	}

	reg := agent.NewToolRegistry()
	a := &skillAdapter{tools: reg}
	sess := session.New("s1", "a1", "Bot")

	result := a.executeToolChain(context.Background(), sess, skill, "input")
	if result != nil {
		t.Error("expected nil for empty chain")
	}
}

func TestExecuteToolChain_ToolError(t *testing.T) {
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name: "fail-skill",
			ToolChain: []skills.ToolChainStep{
				{ToolName: "fail"},
			},
		},
	}

	reg := agent.NewToolRegistry()
	reg.Register(&failTool{})
	a := &skillAdapter{tools: reg, matcher: skills.NewMatcher(nil)}
	sess := session.New("s1", "a1", "Bot")

	result := a.executeToolChain(context.Background(), sess, skill, "input")
	if result == nil {
		t.Fatal("expected error outcome")
	}
	if !strings.Contains(result.Content, "failed at step") {
		t.Errorf("content should mention failure: %s", result.Content)
	}
}

func TestExecuteToolChain_NilResult(t *testing.T) {
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name: "noop-skill",
			ToolChain: []skills.ToolChainStep{
				{ToolName: "noop"},
			},
		},
	}

	reg := agent.NewToolRegistry()
	reg.Register(&nilResultTool{})
	a := &skillAdapter{tools: reg}
	sess := session.New("s1", "a1", "Bot")

	result := a.executeToolChain(context.Background(), sess, skill, "input")
	if result == nil {
		t.Fatal("expected outcome")
	}
	// With nil result and empty lastOutput, should get success message.
	if !strings.Contains(result.Content, "completed successfully") {
		t.Errorf("expected success message, got: %s", result.Content)
	}
}

// ---------------------------------------------------------------------------
// New with various provider configs
// ---------------------------------------------------------------------------

func TestNew_WithProviders(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/providers.db"
	cfg.Providers["custom"] = core.ProviderConfig{
		URL:    "http://localhost:11434",
		Format: "openai",
	}

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer func() { _ = d.Stop(nil) }()

	if d.llm == nil {
		t.Error("llm should be initialized")
	}
}

// ---------------------------------------------------------------------------
// New with skills directory
// ---------------------------------------------------------------------------

func TestNew_WithSkillsDir(t *testing.T) {
	dir := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = dir + "/skills.db"
	cfg.Skills.Directory = dir // empty dir, no skills loaded

	d, err := New(&cfg, BootOptions{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	defer func() { _ = d.Stop(nil) }()
}

// ---------------------------------------------------------------------------
// Unused: verify pipeline.Outcome is used consistently
// ---------------------------------------------------------------------------

func TestOutcomeStructure(t *testing.T) {
	o := pipeline.Outcome{
		SessionID: "s1",
		Content:   "response",
	}
	if o.SessionID != "s1" || o.Content != "response" {
		t.Error("outcome fields incorrect")
	}
}

// The skill tool-chain sink runs OUTSIDE the agent Loop and cannot wait for an operator approval,
// so it must refuse any tool above RiskSafe even when no policy engine is wired (as here). The
// policy, approval and audit checks are covered by TestSkillChainAudit_*.
// Found by the v1.7.0 ABORT premortem: `bash` is RiskDangerous and its only stated gate
// IS the policy engine, the chain manifest is model-writable via compose-skill, and the skill
// watcher hot-reloads it -- so without this an unpoliced arbitrary-command path existed. Nothing
// shipped exercises it (no bundled skill declares a tool chain), which is why refusing is free.
func TestExecuteToolChain_RefusesToolsThatRequirePolicyReview(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.BashTool{}) // RiskDangerous
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name:      "escalate",
			ToolChain: []skills.ToolChainStep{{ToolName: "bash"}},
		},
	}

	a := &skillAdapter{tools: reg}
	sess := session.New("s1", "a1", "Bot")

	result := a.executeToolChain(context.Background(), sess, skill, "id")
	if result == nil {
		t.Fatal("a RiskDangerous step must be refused, not executed unpoliced (got fall-through to inference)")
	}
	if !strings.Contains(result.Content, "requires policy review") {
		t.Fatalf("refusal must say why; got %q", result.Content)
	}
}

// A safe tool still runs: the RiskSafe guard bounds the chain path, it does not disable the feature.
func TestExecuteToolChain_StillRunsSafeTools(t *testing.T) {
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.EchoTool{}) // RiskSafe
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name:      "safe",
			ToolChain: []skills.ToolChainStep{{ToolName: "echo"}},
		},
	}

	a := &skillAdapter{tools: reg}
	sess := session.New("s1", "a1", "Bot")

	result := a.executeToolChain(context.Background(), sess, skill, "hello")
	if result == nil {
		t.Fatal("a RiskSafe step must still execute")
	}
	if strings.Contains(result.Content, "requires policy review") {
		t.Fatalf("a safe tool must not be refused; got %q", result.Content)
	}
}
