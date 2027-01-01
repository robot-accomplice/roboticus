// stdio_diagnostic_test.go pins the v1.0.6 contract for
// MCP-release-blocker-checklist item 4: stdio startup failures must
// produce actionable diagnostics. Pre-v1.0.6 a child that crashed
// during initialization produced only "mcp: initialize failed: EOF"
// — operators had no way to identify the cause without re-running
// the child manually. This suite asserts that the captured-stderr +
// child-exit-state plumbing surfaces real diagnostic content in the
// error message.

package mcp

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	mcpHelperProcessEnv = "ROBOTICUS_MCP_HELPER_PROCESS"
	mcpHelperModeEnv    = "ROBOTICUS_MCP_HELPER_MODE"
)

func mcpHelperCommand(t *testing.T, mode string) (string, []string, map[string]string) {
	t.Helper()
	return os.Args[0], []string{"-test.run=TestMCPHelperProcess"}, map[string]string{
		mcpHelperProcessEnv: "1",
		mcpHelperModeEnv:    mode,
	}
}

func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv(mcpHelperProcessEnv) != "1" {
		return
	}

	switch os.Getenv(mcpHelperModeEnv) {
	case "broken-stderr-exit42":
		_ = writeAll(os.Stderr, []byte("DEPENDENCY_NOT_FOUND fixture marker\n"))
		os.Exit(42)
	case "stderr-flood-exit1":
		payload := append(bytes.Repeat([]byte("A"), 32768), []byte("TAIL_MARKER_OF_STDERR_FLOOD")...)
		_ = writeAll(os.Stderr, payload)
		os.Exit(1)
	case "echo-env":
		// Report the child's actual resolved environment over stdout so the
		// parent can verify env inheritance behaviorally, then stay alive.
		_ = writeAll(os.Stdout, []byte(os.Getenv("MCP_PARENT_FIXTURE")+"|"+os.Getenv("MCP_CHILD_FIXTURE")+"\n"))
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "clean-sleep", "hung-initialize":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	default:
		os.Exit(2)
	}
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// TestConnectStdio_FailureSurfacesChildStderr is the headline
// MCP-checklist-item-4 regression. We spawn a child that writes a
// recognizable error message to stderr then immediately exits.
// ConnectStdio should surface that stderr in the returned error so
// an operator can act on it without re-running anything.
//
// The child uses the current test binary as an in-process helper so
// the fixture is deterministic across CI runners instead of depending
// on shell/pipeline semantics.
func TestConnectStdio_FailureSurfacesChildStderr(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test skipped under -short")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Child writes a marker to stderr, then exits non-zero. The
	// initialize handshake will fail with EOF on stdout (child closed
	// without responding); the diagnostic plumbing must surface the
	// stderr marker AND the non-zero exit.
	const stderrMarker = "DEPENDENCY_NOT_FOUND fixture marker"
	command, args, env := mcpHelperCommand(t, "broken-stderr-exit42")
	_, err := ConnectStdio(
		ctx,
		"test-broken-stdio",
		command,
		args,
		env,
		nil,
		nil,
	)
	if err == nil {
		t.Fatalf("expected ConnectStdio to fail; got nil")
	}
	msg := err.Error()

	// Pre-v1.0.6 contract: error contained only "initialize failed:
	// EOF" — that's still part of the message but must NOT be the
	// only thing.
	if !strings.Contains(msg, "initialize failed") {
		t.Fatalf("expected error to mention 'initialize failed'; got %v", msg)
	}

	// v1.0.6 contract: stderr marker MUST appear in the error so
	// operators see the real cause.
	if !strings.Contains(msg, stderrMarker) {
		t.Fatalf("expected error to surface child stderr marker %q for actionable diagnostics; got %v", stderrMarker, msg)
	}

	// v1.0.6 contract: child exit state MUST appear (either explicit
	// "exit status N" or "child exit:" prefix). This distinguishes
	// "child died" from "child still running but stdout closed."
	if !strings.Contains(msg, "child exit") {
		t.Fatalf("expected error to surface child exit state; got %v", msg)
	}
}

// TestStdioTransport_ChildDiagnosticEmptyOnSuccessfulRun verifies the
// no-op case: a long-lived child that hasn't exited and hasn't
// emitted stderr should produce a "child still running" diagnostic
// (not nothing, since "running" itself is meaningful state) but no
// stderr noise. This rules out spurious diagnostic content polluting
// successful operations.
func TestStdioTransport_ChildDiagnosticEmptyOnSuccessfulRun(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test skipped under -short")
	}

	// Use `sleep 30` as a stand-in for a well-behaved child: alive
	// for the duration of the test, no stderr.
	command, args, env := mcpHelperCommand(t, "clean-sleep")
	transport, err := NewStdioTransport(command, args, env, nil, nil)
	if err != nil {
		t.Fatalf("NewStdioTransport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	// Poll until the diagnostic reports the running child rather than
	// sleeping a fixed duration (the goroutines may not have settled yet
	// on an under-loaded machine where collectStderr hasn't done its first
	// read).
	var diag string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		diag = transport.ChildDiagnostic()
		if strings.Contains(diag, "still running") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(diag, "still running") {
		t.Fatalf("expected diagnostic to indicate child still running; got %q", diag)
	}
	if strings.Contains(diag, "stderr:") {
		t.Fatalf("expected no stderr in diagnostic for clean child; got %q", diag)
	}
}

// TestStdioTransport_ChildDiagnosticHandlesLargeStderr verifies the
// bounded-buffer behavior: a child that floods stderr can't blow up
// the transport's memory. Most-recent stderrBufferLimit bytes are
// retained; the front is trimmed. The diagnostic must indicate
// truncation so operators know they're seeing only the tail.
func TestStdioTransport_ChildDiagnosticHandlesLargeStderr(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test skipped under -short")
	}

	// Generate 32KB of stderr (4× the buffer limit) then exit. The
	// last bytes are a recognizable marker that MUST survive
	// truncation. The prologue ('A' bytes) MUST be dropped.
	const tailMarker = "TAIL_MARKER_OF_STDERR_FLOOD"
	command, args, env := mcpHelperCommand(t, "stderr-flood-exit1")
	transport, err := NewStdioTransport(command, args, env, nil, nil)
	if err != nil {
		t.Fatalf("NewStdioTransport: %v", err)
	}
	// Let the child flood stderr and exit on its own (Done), then Close() to
	// drain — kill is a no-op on the already-reaped child, and Close blocks
	// until the stderr collector sees EOF, so the diagnostic is complete with
	// no timing heuristic.
	select {
	case <-transport.proc.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("child did not exit on its own")
	}
	_ = transport.Close()
	diag := transport.ChildDiagnostic()

	if !strings.Contains(diag, tailMarker) {
		t.Fatalf("expected tail marker %q to survive truncation; got %q", tailMarker, diag)
	}
	if !strings.Contains(diag, "truncated") {
		t.Fatalf("expected diagnostic to indicate truncation when buffer was overflowed; got %q", diag)
	}
}

// TestNewStdioTransport_InheritsParentEnvironment verifies that stdio MCP
// children keep the inherited environment even when cfg.Env provides
// overrides. Pre-fix, setting any env override replaced the entire child
// environment, which broke PATH/HOME-sensitive MCP servers. Since KOP-313 the
// inherited set is the child-env allowlist plus the passthrough list, so the
// fixture arrives as a passthrough name.
func TestNewStdioTransport_InheritsParentEnvironment(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test skipped under -short")
	}
	t.Setenv("MCP_PARENT_FIXTURE", "parent-value")

	command, args, env := mcpHelperCommand(t, "echo-env")
	env["MCP_CHILD_FIXTURE"] = "child-value"
	transport, err := NewStdioTransport(command, args, env, []string{"MCP_PARENT_FIXTURE"}, nil)
	if err != nil {
		t.Fatalf("NewStdioTransport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	// The child reports its resolved environment over stdout. Both the
	// inherited parent var and the override must be present — pre-fix, setting
	// any override replaced the entire child environment.
	line, err := transport.Receive(context.Background())
	if err != nil {
		t.Fatalf("Receive child env: %v", err)
	}
	got := strings.TrimSpace(string(line))
	if got != "parent-value|child-value" {
		t.Fatalf("expected child env %q, got %q", "parent-value|child-value", got)
	}
}

// TestConnectStdio_ContextDeadlineCancelsHungInitialize verifies that a hung
// stdio child no longer outlives the caller's timeout. Pre-fix, Receive()
// blocked forever on ReadBytes('\n') and ConnectStdio ignored the context.
func TestConnectStdio_ContextDeadlineCancelsHungInitialize(t *testing.T) {
	if testing.Short() {
		t.Skip("subprocess test skipped under -short")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	command, args, env := mcpHelperCommand(t, "hung-initialize")
	_, err := ConnectStdio(ctx, "test-hung-stdio", command, args, env, nil, nil)
	if err == nil {
		t.Fatal("expected ConnectStdio to fail on context deadline")
	}
	if !strings.Contains(err.Error(), context.DeadlineExceeded.Error()) {
		t.Fatalf("expected context deadline exceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("ConnectStdio should return promptly after ctx timeout; took %v", elapsed)
	}
}
