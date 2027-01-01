//go:build darwin

package voice

/*
#include <spawn.h>
#include <stdlib.h>
#include <fcntl.h>
#include <sys/types.h>

// responsibility_spawnattrs_setdisclaim is a private libSystem symbol (declared in
// the non-public <spawn_private.h>). Calling it with disclaim=1 makes the spawned
// child disclaim its parent's responsibility, so macOS TCC treats the child as its
// OWN principal. That matters here: the daemon spawning roboticus-speech may itself
// have been launched by a terminal or launchd that carries no Speech usage string,
// and TCC attributes the SFSpeechRecognizer request to the responsible ancestor. If
// that ancestor lacks NSSpeechRecognitionUsageDescription, TCC SIGABRTs the process
// making the request (TCC_CRASHING_DUE_TO_PRIVACY_VIOLATION). Disclaiming makes the
// helper responsible for itself, so its OWN embedded, ad-hoc-signed Info.plist usage
// string applies regardless of how roboticus was started.
//
// weak_import is load-bearing: package voice is imported unconditionally by the daemon,
// so a plain extern makes this PRIVATE symbol a hard load-time dependency of the whole
// roboticus binary. On any macOS where it is absent or renamed, dyld would fail the
// entire process at launch, a total daemon-down for users who never touch voice. Weak-
// importing leaves the address nil instead of failing the load; the runtime probe below
// checks for nil and the mac Speech path degrades to a classified error, never a crash.
extern int responsibility_spawnattrs_setdisclaim(posix_spawnattr_t *attrs, int disclaim) __attribute__((weak_import));

// roboticus_disclaim_available reports whether the weak-imported private symbol resolved at load.
// When it did not (nil address), the disclaim spawn cannot run and the caller degrades the feature.
static int roboticus_disclaim_available(void) {
    return responsibility_spawnattrs_setdisclaim != 0;
}

// roboticus_spawn_speech launches path with argv/envp, the disclaim attribute set, and
// stdin/stdout/stderr redirected to /dev/null and the two capture files. It returns 0
// on a successful spawn (child pid via out_pid) or the failing errno otherwise. The Go
// caller has already confirmed roboticus_disclaim_available() before reaching here, so
// the symbol is non-nil.
static int roboticus_spawn_speech(const char *path, char *const argv[], char *const envp[],
                                  const char *out_path, const char *err_path, pid_t *out_pid) {
    posix_spawnattr_t attr;
    posix_spawn_file_actions_t actions;
    int rc;

    rc = posix_spawnattr_init(&attr);
    if (rc != 0) {
        return rc;
    }
    rc = responsibility_spawnattrs_setdisclaim(&attr, 1);
    if (rc != 0) {
        posix_spawnattr_destroy(&attr);
        return rc;
    }
    rc = posix_spawn_file_actions_init(&actions);
    if (rc != 0) {
        posix_spawnattr_destroy(&attr);
        return rc;
    }
    posix_spawn_file_actions_addopen(&actions, 0, "/dev/null", O_RDONLY, 0);
    posix_spawn_file_actions_addopen(&actions, 1, out_path, O_WRONLY | O_CREAT | O_TRUNC, 0600);
    posix_spawn_file_actions_addopen(&actions, 2, err_path, O_WRONLY | O_CREAT | O_TRUNC, 0600);

    pid_t pid;
    rc = posix_spawn(&pid, path, &actions, &attr, argv, envp);
    posix_spawn_file_actions_destroy(&actions);
    posix_spawnattr_destroy(&attr);
    if (rc != 0) {
        return rc;
    }
    *out_pid = pid;
    return 0;
}
*/
import "C"

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// disclaimSpawnAvailable reports whether the private libSystem disclaim symbol resolved at load. It
// is a var, not a direct cgo call, only so a test can force the miss path without the real symbol
// being absent on the test host; production never reassigns it.
var disclaimSpawnAvailable = func() bool {
	return C.roboticus_disclaim_available() != 0
}

// runMacOSSpeechHelper launches the helper as its own TCC principal (via the disclaim
// spawn above), captures stdout/stderr to files in workDir, and enforces ctx as a hard
// deadline: when ctx is done before the process exits, the child is SIGKILLed and a
// classified error is returned instead of blocking on it. Output goes to files rather
// than pipes because the helper emits one small JSON line and files remove any risk of
// a pipe-buffer stall while the deadline goroutine waits.
func runMacOSSpeechHelper(ctx context.Context, exe string, args []string, workDir string) (stdout, stderr []byte, exitCode int, err error) {
	// The disclaim symbol is weak-imported: an absent symbol leaves it nil rather than failing dyld,
	// so the whole daemon still loads. Here, at the one call site that needs it, its absence degrades
	// the mac Speech feature to a classified error naming the missing capability, never a crash.
	if !disclaimSpawnAvailable() {
		return nil, nil, 0, classify(FailureUnavailable, fmt.Errorf("%s cannot run: the macOS responsibility_spawnattrs_setdisclaim capability is unavailable on this system, so the Speech helper cannot claim its own TCC responsibility", macOSSpeechBinary))
	}
	outPath := filepath.Join(workDir, macOSSpeechStdoutFile)
	errPath := filepath.Join(workDir, macOSSpeechStderrFile)

	argv := append([]string{exe}, args...)
	cargv := make([]*C.char, len(argv)+1)
	for i, a := range argv {
		cargv[i] = C.CString(a)
	}
	defer func() {
		for i := range argv {
			C.free(unsafe.Pointer(cargv[i]))
		}
	}()

	env := os.Environ()
	cenv := make([]*C.char, len(env)+1)
	for i, e := range env {
		cenv[i] = C.CString(e)
	}
	defer func() {
		for i := range env {
			C.free(unsafe.Pointer(cenv[i]))
		}
	}()

	cpath := C.CString(exe)
	defer C.free(unsafe.Pointer(cpath))
	coutPath := C.CString(outPath)
	defer C.free(unsafe.Pointer(coutPath))
	cerrPath := C.CString(errPath)
	defer C.free(unsafe.Pointer(cerrPath))

	var pid C.pid_t
	rc := C.roboticus_spawn_speech(cpath, &cargv[0], &cenv[0], coutPath, cerrPath, &pid)
	if rc != 0 {
		return nil, nil, 0, classify(FailureBackendFailed, fmt.Errorf("spawn %s failed: %w", macOSSpeechBinary, syscall.Errno(rc)))
	}

	type waitResult struct {
		status syscall.WaitStatus
		err    error
	}
	done := make(chan waitResult, 1)
	go func() {
		var ws syscall.WaitStatus
		_, werr := syscall.Wait4(int(pid), &ws, 0, nil)
		done <- waitResult{status: ws, err: werr}
	}()

	select {
	case <-ctx.Done():
		_ = syscall.Kill(int(pid), syscall.SIGKILL)
		<-done // reap the killed child so it does not linger as a zombie
		return nil, nil, 0, classify(FailureBackendFailed, fmt.Errorf("%s transcription exceeded its deadline and was terminated: %w", macOSSpeechBinary, ctx.Err()))
	case r := <-done:
		if r.err != nil {
			return nil, nil, 0, classify(FailureBackendFailed, fmt.Errorf("wait for %s: %w", macOSSpeechBinary, r.err))
		}
		stdout, _ = os.ReadFile(outPath)
		stderr, _ = os.ReadFile(errPath)
		code := 0
		if r.status.Exited() {
			code = r.status.ExitStatus()
		} else {
			// Signaled or stopped: surface as a non-zero code so the caller classifies it.
			code = 128 + int(r.status.Signal())
		}
		return stdout, stderr, code, nil
	}
}
