package proc_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"kopos/internal/proc"
)

// TestHelperProcess is not a real test: re-exec'd as the supervised child via
// os.Args[0] with GO_PROC_HELPER set (the standard os/exec test pattern). Each
// mode exercises one lifecycle aspect.
func TestHelperProcess(t *testing.T) {
	mode := os.Getenv("GO_PROC_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "echo-line": // echo one stdin line to stdout, then stay alive until killed
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		_, _ = fmt.Fprint(os.Stdout, line)
		time.Sleep(time.Hour)
	case "stderr-exit": // write to stderr, exit non-zero
		fmt.Fprint(os.Stderr, "boom: dependency missing")
		os.Exit(3)
	case "sleep": // block until killed
		time.Sleep(time.Hour)
	case "brief": // stay alive briefly (healthy window) then exit on its own (crash)
		time.Sleep(150 * time.Millisecond)
		os.Exit(0)
	case "spew-stderr": // write more than the ring limit, then exit
		for i := 0; i < 5000; i++ {
			fmt.Fprintf(os.Stderr, "noise-line-%05d-padding\n", i)
		}
		os.Exit(1)
	case "echo-env": // report resolved env (inherited parent var | override) to stdout
		_, _ = fmt.Fprintf(os.Stdout, "%s|%s\n", os.Getenv("PROC_PARENT_FIXTURE"), os.Getenv("PROC_CHILD_FIXTURE"))
	case "tee-lines": // 40 stderr lines of about 20 bytes each, far more than a small ring, then exit 0
		for i := 0; i < 40; i++ {
			fmt.Fprintf(os.Stderr, "line-%d-padpadpadpad\n", i)
		}
	case "stderr-ok": // one stderr line, then exit 0
		fmt.Fprint(os.Stderr, "boom\n")
	case "out-and-err": // write to stdout and stderr (interleaved capture), then exit
		_, _ = fmt.Fprint(os.Stdout, "OUT-MARKER\n")
		fmt.Fprint(os.Stderr, "ERR-MARKER\n")
	case "spawn-grandchild": // spawn a long-lived grandchild in our group, report its pid, stay alive
		gc := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		gc.Env = append(os.Environ(), "GO_PROC_HELPER=sleep")
		_ = gc.Start()
		_, _ = fmt.Fprintf(os.Stdout, "%d\n", gc.Process.Pid)
		time.Sleep(time.Hour)
	}
	os.Exit(0)
}

func helper(mode string) proc.Options {
	return proc.Options{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperProcess$"},
		Env:     map[string]string{"GO_PROC_HELPER": mode},
	}
}

func TestProcess_StartError(t *testing.T) {
	if _, err := proc.Start(context.Background(), proc.Options{Command: "this-binary-does-not-exist-xyz"}); err == nil {
		t.Fatal("expected start error for a nonexistent command")
	}
	if _, err := proc.Start(context.Background(), proc.Options{}); err == nil {
		t.Fatal("expected error for empty command")
	}
}

func TestProcess_StdinStdout(t *testing.T) {
	opts := helper("echo-line")
	opts.Stdin, opts.Stdout = true, true
	p, err := proc.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()

	if _, err := io.WriteString(p.Stdin(), "ping\n"); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	line, err := p.Stdout().ReadString('\n')
	if err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	if strings.TrimSpace(line) != "ping" {
		t.Fatalf("stdout = %q, want ping", line)
	}
}

func TestProcess_StderrDiagnosticAndExit(t *testing.T) {
	p, err := proc.Start(context.Background(), helper("stderr-exit"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("child did not exit")
	}
	if !p.Exited() || p.ExitErr() == nil {
		t.Fatalf("expected non-zero exit; exited=%v err=%v", p.Exited(), p.ExitErr())
	}
	diag := p.Diagnostic()
	if !strings.Contains(diag, "dependency missing") {
		t.Fatalf("diagnostic missing stderr: %q", diag)
	}
	if !strings.Contains(diag, "exit status 3") {
		t.Fatalf("diagnostic missing exit status: %q", diag)
	}
}

func TestProcess_CloseKillsAndDrains(t *testing.T) {
	p, err := proc.Start(context.Background(), helper("sleep"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
		t.Fatal("child exited on its own; expected it to be alive until Close")
	case <-time.After(150 * time.Millisecond):
	}
	done := make(chan struct{})
	go func() { _ = p.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return (child not reaped)")
	}
	if !p.Exited() {
		t.Fatal("child not reaped after Close")
	}
	_ = p.Close() // idempotent
}

func TestProcess_CtxCancelKills(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	p, err := proc.Start(ctx, helper("sleep"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()
	cancel()
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("child not killed on context cancel")
	}
}

func TestProcess_EnvMergedOverParent(t *testing.T) {
	t.Setenv("PROC_PARENT_FIXTURE", "from-parent")
	opts := helper("echo-env")
	opts.Stdout = true
	opts.Env["PROC_CHILD_FIXTURE"] = "from-opts"
	p, err := proc.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()

	line, err := p.Stdout().ReadString('\n')
	if err != nil {
		t.Fatalf("read env line: %v", err)
	}
	// Inherited parent var AND the per-process override must both reach the
	// child — opts.Env merges over os.Environ(), it does not replace it.
	if got := strings.TrimSpace(line); got != "from-parent|from-opts" {
		t.Fatalf("env = %q, want from-parent|from-opts", got)
	}
}

func TestProcess_CombinedOutputCapture(t *testing.T) {
	var out bytes.Buffer
	opts := helper("out-and-err")
	opts.CombinedOutput = &out
	p, err := proc.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("child did not exit")
	}
	// cmd.Wait (in watchExit) flushes the copy goroutines, so both streams are
	// fully captured into the single writer once the child is reaped.
	got := out.String()
	if !strings.Contains(got, "OUT-MARKER") || !strings.Contains(got, "ERR-MARKER") {
		t.Fatalf("combined output missing a stream: %q", got)
	}
}

func TestProcess_CombinedOutputRejectsPipeMode(t *testing.T) {
	var out bytes.Buffer
	opts := helper("out-and-err")
	opts.CombinedOutput = &out
	opts.Stdout = true // illegal: capture mode and pipe mode are mutually exclusive
	if _, err := proc.Start(context.Background(), opts); err == nil {
		t.Fatal("expected Start to reject CombinedOutput combined with Stdout")
	}
}

func TestProcess_StderrRingBounded(t *testing.T) {
	opts := helper("spew-stderr")
	opts.StderrLimit = 4 * 1024
	p, err := proc.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	<-p.Done()
	diag := p.Diagnostic()
	if !strings.Contains(diag, "truncated to last 4096 bytes") {
		t.Fatalf("expected truncation marker: %q", diag[:min(200, len(diag))])
	}
	// The tail (highest line numbers) must survive, the head must not.
	if !strings.Contains(diag, "noise-line-04999") {
		t.Fatal("most-recent stderr line missing (tail not preserved)")
	}
	if strings.Contains(diag, "noise-line-00000") {
		t.Fatal("oldest stderr line present (front not trimmed)")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
