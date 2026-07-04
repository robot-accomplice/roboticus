//go:build windows

package proc

import (
	"context"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// isProcessInJob wraps kernel32!IsProcessInJob (absent from x/sys/windows
// v0.42.0). Result reports whether process is a member of job.
func isProcessInJob(t *testing.T, process, job windows.Handle) bool {
	t.Helper()
	proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")
	var result int32
	r, _, err := proc.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&result)))
	if r == 0 {
		t.Fatalf("IsProcessInJob failed: %v", err)
	}
	return result != 0
}

// TestStartEnrollsChildInKillOnCloseJob is the load-bearing intent check: a
// child spawned through the proc seam must be a member of the daemon-wide
// kill-on-close job, because that membership is the ONLY thing that reaps the
// llama-server sidecars when the daemon is killed abruptly (Windows `daemon
// stop` → TerminateProcess, no graceful shutdown). If a future refactor drops
// the assignChildToJob call, this fails.
func TestStartEnrollsChildInKillOnCloseJob(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A child that lingers long enough to be inspected while alive.
	p, err := Start(ctx, Options{Command: "cmd", Args: []string{"/c", "ping", "-n", "10", "127.0.0.1"}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = p.Close() }()

	job, err := ensureJob()
	if err != nil {
		t.Fatalf("ensureJob: %v", err)
	}

	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, uint32(p.cmd.Process.Pid))
	if err != nil {
		t.Fatalf("OpenProcess(child): %v", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()

	if !isProcessInJob(t, h, job) {
		t.Fatal("child spawned via proc.Start is NOT in the kill-on-close job; it would be orphaned on abrupt daemon exit")
	}
}

// TestEnsureJobIsSingletonWithKillOnClose verifies the job is created once, the
// handle is stable across calls, and it carries the KILL_ON_JOB_CLOSE flag that
// makes daemon-process-exit terminate the assigned sidecars.
func TestEnsureJobIsSingletonWithKillOnClose(t *testing.T) {
	h1, err := ensureJob()
	if err != nil {
		t.Fatalf("ensureJob (1): %v", err)
	}
	h2, err := ensureJob()
	if err != nil {
		t.Fatalf("ensureJob (2): %v", err)
	}
	if h1 != h2 {
		t.Fatalf("ensureJob returned different handles %v vs %v; job must be a process singleton", h1, h2)
	}

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	var retLen uint32
	if err := windows.QueryInformationJobObject(
		h1,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
		&retLen,
	); err != nil {
		t.Fatalf("QueryInformationJobObject: %v", err)
	}
	if info.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE == 0 {
		t.Fatal("job is missing JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE; sidecars would survive daemon exit")
	}
}
