//go:build windows

package proc

import (
	"fmt"
	"os/exec"
	"sync"
	"unsafe"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
)

// jobObjectAccess is the minimum access mask AssignProcessToJobObject needs on
// the child handle: set-quota (job membership is a quota change) plus terminate
// (the job may terminate the process on close).
const jobObjectAccess = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE

// The daemon-wide kill-on-close job. Its handle (jobHandle) is created exactly
// once and deliberately never closed: it closes only when the daemon PROCESS
// exits, and JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE makes that handle-close
// terminate every child still assigned to it. That is the backstop for the
// abrupt path — `roboticus daemon stop` on Windows escalates to TerminateProcess,
// which runs no graceful shutdown, so the per-child context-cancel kill in
// killOnCancel never fires and the supervised sidecars (llama-server) would
// otherwise be orphaned and keep libomp140.x86_64.dll locked past daemon exit.
var (
	jobOnce   sync.Once
	jobHandle windows.Handle
	jobErr    error
)

// ensureJob lazily creates the process-wide kill-on-close job the first time a
// child is spawned (which is daemon startup) and keeps its handle open for the
// process lifetime. Lazy creation at the single spawn seam means no spawn site
// can bypass it, and there is no startup-ordering dependency to get wrong.
func ensureJob() (windows.Handle, error) {
	jobOnce.Do(func() {
		jobHandle, jobErr = newKillOnCloseJob()
	})
	return jobHandle, jobErr
}

// assignChildToJob puts a freshly-started child into the kill-on-close job. It
// runs immediately after cmd.Start (so cmd.Process.Pid exists); on Windows 8+
// any process the child later spawns automatically joins the same job, so the
// whole sidecar subtree is covered. The children this fixes (llama-server) spawn
// no grandchildren, so there is no meaningful assign-window race for them.
//
// A failure is logged loudly but never fails the spawn: degrading to the pre-fix
// behavior (the child runs, just unmanaged by the job) is strictly better than
// refusing to run the local embedder/chat host at all — e.g. on a host where the
// daemon was itself launched inside an un-nestable job. Fail loud, degrade,
// never silently swallow.
func assignChildToJob(cmd *exec.Cmd) {
	if err := assignChildToJobErr(cmd); err != nil {
		log.Warn().Err(err).
			Msg("could not assign sidecar to the kill-on-close job; it will run but may be orphaned (and hold locked DLLs) if the daemon is killed abruptly instead of shut down gracefully")
	}
}

// assignChildToJobErr does the work and returns the error, kept separate from
// the logging wrapper so the assignment path is unit-testable on a Windows host.
func assignChildToJobErr(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return fmt.Errorf("proc: assign to job: child not started")
	}
	job, err := ensureJob()
	if err != nil {
		return err
	}
	pid := uint32(cmd.Process.Pid)
	h, err := windows.OpenProcess(jobObjectAccess, false, pid)
	if err != nil {
		return fmt.Errorf("proc: OpenProcess(%d) for job assign: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		return fmt.Errorf("proc: AssignProcessToJobObject(%d): %w", pid, err)
	}
	return nil
}

// newKillOnCloseJob creates a job object that terminates every process in it when its last handle
// closes. The daemon-wide job and each StartInGroup job (group_windows.go) use it.
func newKillOnCloseJob() (windows.Handle, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("proc: CreateJobObject: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		h,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(h)
		return 0, fmt.Errorf("proc: SetInformationJobObject(kill-on-close): %w", err)
	}
	return h, nil
}
