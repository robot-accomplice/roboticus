//go:build windows

package proc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
)

// jobKillExitCode is the exit code a process gets when its group's job is terminated. It is the
// code os.Process.Kill uses on Windows, so a reaped child reads the same either way.
const jobKillExitCode = 1

// ntResumeProcess resumes every thread of a process. os/exec closes the main thread handle after
// CreateProcess, so ResumeThread is not available, and x/sys/windows does not wrap this call.
var ntResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// groupJobs holds the job of each process started through StartInGroup until KillGroup takes it.
var (
	groupJobsMu sync.Mutex
	groupJobs   = map[*os.Process]windows.Handle{}
)

// configureProcessGroup is a no-op on Windows. proc.Start uses it, and process-group semantics are
// not wired for that path (Carbonyl's pre-seam Windows path likewise killed only the child).
// proc.Start children are covered by the daemon-wide job instead (job_windows.go).
func configureProcessGroup(cmd *exec.Cmd) {}

// startInGroup starts cmd suspended, puts it in a new kill-on-close job, and then resumes it. The
// child cannot start a process before it is in the job, so the job holds every process it starts.
//
// The job also has JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE: if the daemon exits without a reap, the
// handle closes and the subtree dies with it.
//
// If the job cannot be made, the child still runs and a warning is logged: running the tool with
// the old child-only kill is better than refusing it. If the child cannot be resumed, it is killed
// and waited on, and the error is returned, because a child left suspended never finishes.
func startInGroup(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	job, err := newGroupJob(pid)
	if err != nil {
		log.Warn().Err(err).Int("pid", pid).
			Msg("could not put the command in a job object; it runs, but processes it starts will not be reaped with it")
	} else {
		groupJobsMu.Lock()
		groupJobs[cmd.Process] = job
		groupJobsMu.Unlock()
	}
	if err := resumeProcess(pid); err != nil {
		_ = killProcessGroup(cmd.Process)
		_ = cmd.Wait()
		return fmt.Errorf("proc: resume grouped child %d: %w", pid, err)
	}
	return nil
}

// newGroupJob creates a kill-on-close job and assigns the process to it.
func newGroupJob(pid int) (windows.Handle, error) {
	job, err := newKillOnCloseJob()
	if err != nil {
		return 0, err
	}
	h, err := windows.OpenProcess(jobObjectAccess, false, uint32(pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("proc: OpenProcess(%d) for group job: %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("proc: AssignProcessToJobObject(%d) for group job: %w", pid, err)
	}
	return job, nil
}

// resumeProcess resumes a process that was started with CREATE_SUSPENDED.
func resumeProcess(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_SUSPEND_RESUME, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess: %w", err)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	if status, _, _ := ntResumeProcess.Call(uintptr(h)); status != 0 {
		return fmt.Errorf("NtResumeProcess: NTSTATUS %#x", status)
	}
	return nil
}

// killProcessGroup reaps the process's job when StartInGroup made one: the process and everything
// it started. Otherwise it kills only the process, and any grandchild survives.
//
// The job is taken out of groupJobs, so each job is terminated and closed once.
//
// A process whose Wait already ran has a CLOSED handle, and TerminateProcess on it reports
// ERROR_INVALID_HANDLE, which Go surfaces as EINVAL rather than os.ErrProcessDone. TurnGroup.Reap
// treats only ErrProcessDone as "already gone, not a failure" (turn_group.go), so without this
// translation every finished-then-reaped process reads as a failed reap on Windows.
func killProcessGroup(p *os.Process) error {
	groupJobsMu.Lock()
	job, ok := groupJobs[p]
	delete(groupJobs, p)
	groupJobsMu.Unlock()
	if ok {
		return terminateJob(job)
	}
	if err := p.Kill(); err != nil {
		if errors.Is(err, syscall.EINVAL) {
			return os.ErrProcessDone
		}
		return err
	}
	return nil
}

// jobBasicAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION, which x/sys/windows does not define.
type jobBasicAccounting struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

// terminateJob kills every process in the job and closes it. It returns os.ErrProcessDone when the
// job was already empty, so a reap of a finished command does not count as a kill (see
// TurnGroup.Reap).
func terminateJob(job windows.Handle) error {
	defer func() { _ = windows.CloseHandle(job) }()
	var info jobBasicAccounting
	if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
		return fmt.Errorf("proc: QueryInformationJobObject: %w", err)
	}
	if err := windows.TerminateJobObject(job, jobKillExitCode); err != nil {
		return fmt.Errorf("proc: TerminateJobObject: %w", err)
	}
	if info.ActiveProcesses == 0 {
		return os.ErrProcessDone
	}
	return nil
}
