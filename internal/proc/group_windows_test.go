//go:build windows

package proc

import (
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// groupResumeDeadline bounds how long a resumed child may take to run a trivial command and exit.
const groupResumeDeadline = 10 * time.Second

// The grandchild tests (group_test.go, turn_group_test.go, internal/pipeline/turn_reap_test.go) check
// the outcome. This checks the mechanism: the child that StartInGroup starts is in the job that
// KillGroup terminates. If StartInGroup falls back to running the child without a job, this fails.
func TestStartInGroupPutsTheChildInItsOwnJob(t *testing.T) {
	cmd := exec.Command("cmd", "/c", "ping", "-n", "10", "127.0.0.1")
	if err := StartInGroup(cmd); err != nil {
		t.Fatalf("StartInGroup: %v", err)
	}
	t.Cleanup(func() { _ = KillGroup(cmd.Process); _ = cmd.Wait() })

	groupJobsMu.Lock()
	job, ok := groupJobs[cmd.Process]
	groupJobsMu.Unlock()
	if !ok {
		t.Fatal("StartInGroup registered no job, so KillGroup would kill the child alone")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("OpenProcess(child): %v", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if !isProcessInJob(t, h, job) {
		t.Fatal("the child is not in the job registered for it")
	}
}

// StartInGroup starts the child suspended. A child that is never resumed never exits, so a trivial
// command that does not finish means the resume step is broken.
func TestStartInGroupResumesTheChild(t *testing.T) {
	cmd := exec.Command("cmd", "/c", "exit", "0")
	if err := StartInGroup(cmd); err != nil {
		t.Fatalf("StartInGroup: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the child did not exit cleanly: %v", err)
		}
	case <-time.After(groupResumeDeadline):
		_ = KillGroup(cmd.Process)
		t.Fatal("the child did not finish; it is still suspended")
	}
	if err := KillGroup(cmd.Process); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("KillGroup after exit = %v, want nil or os.ErrProcessDone", err)
	}
}
