//go:build !windows

package proc_test

import (
	"context"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"roboticus/internal/proc"
)

// TestProcess_ProcessGroupReapsGrandchild encodes the whole point of
// ProcessGroup: killing the child must also kill grandchildren it spawned (a
// browser's renderer processes, say), not orphan them. The helper spawns a
// long-lived grandchild in the same group and reports its pid; after Close the
// grandchild must be gone.
func TestProcess_ProcessGroupReapsGrandchild(t *testing.T) {
	opts := helper("spawn-grandchild")
	opts.Stdout = true
	opts.ProcessGroup = true
	p, err := proc.Start(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Close() }()

	line, err := p.Stdout().ReadString('\n')
	if err != nil {
		t.Fatalf("read grandchild pid: %v", err)
	}
	gcPid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("parse grandchild pid %q: %v", line, err)
	}
	if err := syscall.Kill(gcPid, 0); err != nil {
		t.Fatalf("grandchild %d should be alive before Close: %v", gcPid, err)
	}

	_ = p.Close() // group kill — must take the grandchild with it

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(gcPid, 0); err != nil {
			return // grandchild reaped
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("grandchild %d survived Close — process group was not killed", gcPid)
}
