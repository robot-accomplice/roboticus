package core

import (
	"bytes"
	"context"
	"os/exec"
	"time"
)

// ProcessRunner abstracts subprocess execution. Enables mock injection
// for testing script plugins and browser launching without real processes.
type ProcessRunner interface {
	Run(ctx context.Context, name string, args []string, dir string, env []string) (stdout []byte, stderr []byte, err error)
}

// OSProcessRunner is the real implementation using exec.CommandContext.
//
// Sandbox optionally confines the child before it starts. It carries the same
// func(*exec.Cmd) shape as proc.Options.Sandbox so a supervised child and a
// script child are confined through one contract, and it lives on the runner
// because Run is the only place an exec.Cmd exists for a sandbox to act on.
// nil leaves the child unconfined (the posture when sandboxing is disabled).
type OSProcessRunner struct {
	Sandbox func(*exec.Cmd)
}

// maxCapturedOutputBytes bounds the in-memory capture of a subprocess's stdout
// and stderr at WRITE time. Without it a chatty or runaway child (an allowlisted
// build tool under scoped_cli, or bash) balloons the heap to GBs before a
// caller's post-hoc length cap can truncate — that cap runs only after the
// process exits, too late to prevent the allocation. Generous enough for real
// build logs; callers wanting less truncate the returned bytes.
const maxCapturedOutputBytes = 32 << 20 // 32 MiB per stream

// processWaitDelay bounds how long Run waits after the context is cancelled
// before force-terminating, so a child holding a pipe open can't hang the runner.
const processWaitDelay = 5 * time.Second

// cappedBuffer drops writes past a byte limit so memory is bounded at write time.
// It reports full consumption so the child's pipe never blocks (output past the
// cap is discarded, not back-pressured).
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if remaining := b.limit - b.buf.Len(); remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

// Run executes a subprocess and captures its (write-time-bounded) output. The
// child runs in its own process group so a timeout/cancel kills the whole tree
// (child + grandchildren, e.g. cargo -> rustc -> linker) rather than orphaning
// grandchildren to PID 1.
func (r OSProcessRunner) Run(ctx context.Context, name string, args []string, dir string, env []string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = env
	}
	if r.Sandbox != nil {
		r.Sandbox(cmd)
	}
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = processWaitDelay
	stdout := &cappedBuffer{limit: maxCapturedOutputBytes}
	stderr := &cappedBuffer{limit: maxCapturedOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	return stdout.buf.Bytes(), stderr.buf.Bytes(), err
}
