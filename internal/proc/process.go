// Package proc is the single seam for roboticus-supervised child processes.
//
// MCP stdio servers, the Carbonyl browser, and the embedder sidecar all need
// the same lifecycle: spawn with a merged env, optionally pipe stdin/stdout,
// capture a bounded tail of stderr for diagnostics, reap the child on exit,
// kill it when a context is cancelled, and Close() it deterministically
// (kill + wait for reap + drain stderr). Before this package each caller
// re-implemented that loop (and they diverged — e.g. MCP rooted its receive
// context at context.Background() and never reaped children on daemon stop).
// Process owns it once; Supervisor (restart/health) layers on top for the
// embedder sidecar.
package proc

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DefaultStderrLimit is the bounded stderr ring size. The most-recent bytes are
// what's diagnostic at failure time (a traceback / error line), so the front is
// dropped when over capacity.
const DefaultStderrLimit = 8 * 1024

// stderrDrainGrace bounds how long Close waits for the stderr collector to see
// EOF after the child is reaped. Normally EOF arrives immediately (the kernel
// closes the child's fds on exit). It can stall only if a grandchild inherited
// the stderr pipe and outlives the child — arbitrary MCP server commands can do
// this — so after the grace we force-close the read end to unblock the collector
// rather than let daemon shutdown hang forever.
const stderrDrainGrace = 2 * time.Second

// Options configures a child process. Only Command is required.
type Options struct {
	Command string
	Args    []string
	// Env is merged over the base environment as KEY=VALUE entries.
	Env map[string]string
	// BaseEnv, when non-nil, replaces os.Environ() as the base environment. An MCP server passes
	// security.ChildEnv here so the daemon secrets never reach the child (KOP-313).
	BaseEnv []string
	Dir     string

	// Pipe mode (streaming children, e.g. MCP stdio): Stdin/Stdout request the
	// corresponding pipe, read/written via Stdin()/Stdout(); accessors return
	// nil otherwise. Stderr is captured into a bounded ring (StderrLimit, <=0 =>
	// DefaultStderrLimit) surfaced by Diagnostic().
	Stdin       bool
	Stdout      bool
	StderrLimit int

	// StderrTee, when set, receives every stderr byte as it is read, in addition
	// to the bounded ring. The ring keeps only the last StderrLimit bytes and is
	// surfaced only by Diagnostic() at failure time, so without a tee a HEALTHY
	// child's whole log stream is discarded. That is the gap this closes: the
	// bundled llama-server logs one line per request naming the prompt prefix it
	// reused, and a latency investigation could not read ANY of it, because the
	// server was healthy and the ring had long since rolled over.
	//
	// Writes happen on the single collector goroutine, so the writer needs no
	// locking of its own. The child's stdout is NOT teed; llama.cpp and the other
	// sidecars log to stderr.
	StderrTee io.Writer

	// Capture mode (one-shot full output, e.g. the Carbonyl browser): when
	// CombinedOutput is set, the child's stdout AND stderr are written to it and
	// no pipes or stderr ring are created. Mutually exclusive with
	// Stdin/Stdout/StderrLimit — the child either streams over pipes or dumps a
	// full transcript, not both.
	CombinedOutput io.Writer

	// ProcessGroup runs the child in its own process group and directs kills at
	// the whole group, so grandchildren (e.g. a browser's renderer processes)
	// are reaped too instead of being orphaned.
	ProcessGroup bool

	// Sandbox, when set, is applied to the *exec.Cmd before Start (uid/gid,
	// no-new-privs, Landlock, etc.). It is the one place child confinement is
	// wired, so every supervised child is confined consistently.
	Sandbox func(*exec.Cmd)
}

// Process is a running (or exited) supervised child. Safe for concurrent use.
type Process struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader

	processGroup bool

	stderrLimit int
	stderrTee   io.Writer
	stderrMu    sync.Mutex
	stderrBuf   []byte
	stderrDone  chan struct{}
	stderrR     io.Closer // read end; force-closed by Close to unblock a stalled drain

	waitMu   sync.RWMutex
	exited   bool
	waitErr  error
	waitDone chan struct{}

	closeOnce sync.Once
}

// resolveExecutable validates and resolves a child command path before exec.
func resolveExecutable(command string) (string, error) {
	if strings.TrimSpace(command) == "" {
		return "", fmt.Errorf("proc: empty command")
	}
	if strings.ContainsAny(command, "\x00\r\n") {
		return "", fmt.Errorf("proc: invalid control character in command")
	}
	resolved, err := exec.LookPath(command)
	if err != nil {
		return "", fmt.Errorf("proc: resolve %q: %w", command, err)
	}
	cleaned := filepath.Clean(resolved)
	info, err := os.Stat(cleaned)
	if err != nil {
		return "", fmt.Errorf("proc: stat %q: %w", cleaned, err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("proc: command %q is a directory", cleaned)
	}
	return cleaned, nil
}

// Start spawns the child. The child is killed when ctx is cancelled, so the
// caller's lifecycle owns the process — never pass context.Background() for a
// long-lived child. Returns an error if the process cannot be started.
func Start(ctx context.Context, opts Options) (*Process, error) {
	if opts.Command == "" {
		return nil, fmt.Errorf("proc: empty command")
	}
	if opts.CombinedOutput != nil && (opts.Stdin || opts.Stdout || opts.StderrLimit != 0) {
		return nil, fmt.Errorf("proc: CombinedOutput is mutually exclusive with Stdin/Stdout/StderrLimit")
	}
	resolvedCmd, err := resolveExecutable(opts.Command)
	if err != nil {
		return nil, err
	}
	for _, arg := range opts.Args {
		if strings.ContainsRune(arg, '\x00') {
			return nil, fmt.Errorf("proc: invalid NUL byte in argument")
		}
	}

	cmd := exec.Command(resolvedCmd, opts.Args...)
	cmd.Dir = opts.Dir
	cmd.Env = os.Environ()
	if opts.BaseEnv != nil {
		cmd.Env = append([]string{}, opts.BaseEnv...)
	}
	for k, v := range opts.Env {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, v))
	}
	if opts.ProcessGroup {
		configureProcessGroup(cmd)
	}
	if opts.Sandbox != nil {
		opts.Sandbox(cmd)
	}

	p := &Process{
		cmd:          cmd,
		processGroup: opts.ProcessGroup,
		stderrDone:   make(chan struct{}),
		waitDone:     make(chan struct{}),
	}

	collectStderr, err := p.wireIO(cmd, opts)
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		if collectStderr != nil {
			collectStderr() // closes the unused pipe ends and stderrDone
		} else {
			close(p.stderrDone)
		}
		return nil, fmt.Errorf("proc: start %q: %w", opts.Command, err)
	}

	// Windows: enroll the child in the daemon-wide kill-on-close job so it is
	// reaped when the daemon exits, including the abrupt TerminateProcess path
	// where no graceful shutdown (and thus no killOnCancel) runs. No-op off
	// Windows. Done before the watch goroutines and while we still hold the only
	// reference to cmd, so nothing races the Pid we read.
	assignChildToJob(cmd)

	if collectStderr != nil {
		go collectStderr()
	}
	go p.watchExit()
	go p.killOnCancel(ctx)

	return p, nil
}

// wireIO configures the child's stdio per the selected mode and returns the
// stderr-collection func to run (nil in capture mode, where exec.Cmd copies the
// combined output and cmd.Wait flushes it). On a setup error nothing has been
// started yet.
func (p *Process) wireIO(cmd *exec.Cmd, opts Options) (func(), error) {
	if opts.CombinedOutput != nil {
		// Capture mode: stdout+stderr to the caller's writer. exec.Cmd copies
		// via its own goroutines and cmd.Wait waits for them, so the transcript
		// is complete once the child is reaped. No ring to drain.
		cmd.Stdout = opts.CombinedOutput
		cmd.Stderr = opts.CombinedOutput
		close(p.stderrDone)
		return nil, nil
	}

	limit := opts.StderrLimit
	if limit <= 0 {
		limit = DefaultStderrLimit
	}
	p.stderrLimit = limit
	p.stderrTee = opts.StderrTee

	if opts.Stdin {
		w, err := cmd.StdinPipe()
		if err != nil {
			return nil, fmt.Errorf("proc: stdin pipe: %w", err)
		}
		p.stdin = w
	}
	if opts.Stdout {
		r, err := cmd.StdoutPipe()
		if err != nil {
			return nil, fmt.Errorf("proc: stdout pipe: %w", err)
		}
		p.stdout = bufio.NewReader(r)
	}

	// Capture stderr via an explicit os.Pipe rather than Cmd.StderrPipe: we call
	// cmd.Wait() concurrently in watchExit, and the StderrPipe contract forbids
	// Wait before all pipe reads complete. With our own pipe, collectStderr
	// drains it independently of Wait.
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("proc: stderr pipe: %w", err)
	}
	cmd.Stderr = stderrW
	p.stderrR = stderrR
	return func() {
		// The child holds the write end once started; close our copy so the
		// reader sees EOF on child exit. (Also runs on the start-failure path to
		// release both ends.)
		_ = stderrW.Close()
		p.collectStderr(stderrR)
	}, nil
}

// Stdin returns the child's stdin writer, or nil if Options.Stdin was false.
func (p *Process) Stdin() io.WriteCloser { return p.stdin }

// Stdout returns the child's buffered stdout reader, or nil if Options.Stdout
// was false.
func (p *Process) Stdout() *bufio.Reader { return p.stdout }

// Done is closed when the child has exited and been reaped.
func (p *Process) Done() <-chan struct{} { return p.waitDone }

// ExitErr returns the cmd.Wait() result (carries the exit code) once the child
// has exited, or nil while it is still running.
func (p *Process) ExitErr() error {
	p.waitMu.RLock()
	defer p.waitMu.RUnlock()
	return p.waitErr
}

// Exited reports whether the child has exited and been reaped.
func (p *Process) Exited() bool {
	p.waitMu.RLock()
	defer p.waitMu.RUnlock()
	return p.exited
}

// Diagnostic returns a human-readable summary of the child's observed state:
// the captured stderr tail (with a truncation marker if the ring was full) plus
// the exit status once reaped. Empty when nothing useful is available.
func (p *Process) Diagnostic() string {
	p.stderrMu.Lock()
	stderrSnap := append([]byte(nil), p.stderrBuf...)
	full := len(p.stderrBuf) >= p.stderrLimit
	p.stderrMu.Unlock()

	p.waitMu.RLock()
	exited, waitErr := p.exited, p.waitErr
	p.waitMu.RUnlock()

	var parts []string
	if exited {
		if waitErr != nil {
			parts = append(parts, fmt.Sprintf("child %v", waitErr))
		} else {
			parts = append(parts, "child exited cleanly")
		}
	}
	if text := strings.TrimRight(string(stderrSnap), "\n \t"); text != "" {
		marker := ""
		if full {
			marker = fmt.Sprintf(" (truncated to last %d bytes)", p.stderrLimit)
		}
		parts = append(parts, fmt.Sprintf("stderr%s: %q", marker, text))
	}
	return strings.Join(parts, "; ")
}

// Close kills the child (if still running) and waits — bounded by the reap and
// stderr-drain completing — so the caller always has a complete Diagnostic()
// afterward. Idempotent.
func (p *Process) Close() error {
	var killErr error
	p.closeOnce.Do(func() {
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if err := p.kill(); err != nil && !p.Exited() {
			killErr = err
		}
		<-p.waitDone // reaped (bounded: SIGKILL cannot be ignored)
		// Drain stderr so Diagnostic() is complete, but force-close the read
		// end if a grandchild kept the pipe open past the grace period. In
		// capture mode stderrDone is already closed (no ring), so this returns
		// immediately and stderrR is never touched.
		select {
		case <-p.stderrDone:
		case <-time.After(stderrDrainGrace):
			if p.stderrR != nil {
				_ = p.stderrR.Close()
			}
			<-p.stderrDone
		}
	})
	return killErr
}

func (p *Process) collectStderr(pipe io.ReadCloser) {
	defer func() {
		_ = pipe.Close()
		close(p.stderrDone)
	}()
	chunk := make([]byte, 4096)
	for {
		n, err := pipe.Read(chunk)
		if n > 0 {
			p.appendStderr(chunk[:n])
			if p.stderrTee != nil {
				// A failed tee write must not stop the drain: the ring is the
				// supervisor's failure diagnostic and losing it would turn a full
				// disk into an unexplained child failure.
				_, _ = p.stderrTee.Write(chunk[:n])
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *Process) appendStderr(b []byte) {
	p.stderrMu.Lock()
	defer p.stderrMu.Unlock()
	p.stderrBuf = append(p.stderrBuf, b...)
	if overflow := len(p.stderrBuf) - p.stderrLimit; overflow > 0 {
		p.stderrBuf = p.stderrBuf[overflow:]
	}
}

func (p *Process) watchExit() {
	err := p.cmd.Wait()
	p.waitMu.Lock()
	p.waitErr = err
	p.exited = true
	p.waitMu.Unlock()
	// Wait for the stderr collector to finish draining before signaling Done, so a caller that
	// reads Diagnostic() after <-Done() always sees the captured stderr rather than an empty buffer
	// mid-drain (the exit reap and the pipe drain are separate goroutines). Bounded by
	// stderrDrainGrace so a grandchild that holds the stderr pipe open past the child's exit cannot
	// wedge Done() forever — the same grace Close already waits on.
	select {
	case <-p.stderrDone:
	case <-time.After(stderrDrainGrace):
	}
	close(p.waitDone)
}

// killOnCancel binds the child's lifetime to ctx: when ctx is cancelled (or the
// child exits on its own), the process is killed. This is what makes a long-lived
// child stop on daemon shutdown without the caller re-implementing it.
func (p *Process) killOnCancel(ctx context.Context) {
	select {
	case <-ctx.Done():
		_ = p.kill()
	case <-p.waitDone:
	}
}

// kill terminates the child — the whole process group when ProcessGroup was set
// (so grandchildren are reaped too), otherwise just the child.
func (p *Process) kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	if p.processGroup {
		return killProcessGroup(p.cmd.Process)
	}
	return p.cmd.Process.Kill()
}
