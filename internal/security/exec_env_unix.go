//go:build unix

package security

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// execEnvFD names the inherited pipe that carries the full environment across the re-exec.
// The KOPOS_ prefix keeps it out of every child environment (ChildEnv).
const execEnvFD = "KOPOS_EXEC_ENV_FD"

// HideExecEnv keeps secrets out of the environment block that the kernel shows to other
// processes of the same user. macOS returns that block through sysctl kern.procargs2, and Linux
// through /proc/<pid>/environ. It is the block from exec time: os.Unsetenv does not change it, and
// no Seatbelt rule blocks the sysctl without breaking ordinary commands. So a confined child could
// read KOPOS_MASTER_KEY or a provider key from its parent (KOP-313).
//
// The first call re-execs the binary with only the ChildEnv allowlist in its environment and
// sends the full environment through a pipe. The new image calls HideExecEnv again, reads the
// pipe and restores every variable with os.Setenv, so the process sees what it was started with.
// main calls it first, so every command that runs tools in-process is covered.
func HideExecEnv() error {
	if raw, ok := os.LookupEnv(execEnvFD); ok {
		return restoreExecEnv(raw)
	}
	full := os.Environ()
	visible := ChildEnv(full, nil)
	if len(visible) == len(full) {
		return nil // nothing beyond the allowlist: no re-exec
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("hide exec env: %w", err)
	}
	fds := make([]int, 2)
	if err := unix.Pipe(fds); err != nil {
		return fmt.Errorf("hide exec env: pipe: %w", err)
	}
	r, w := fds[0], fds[1]
	// Nothing reads the pipe until after exec, so the whole payload must fit in its buffer. A
	// non-blocking write fails instead of blocking forever when it does not.
	payload := []byte(strings.Join(full, "\x00"))
	err = unix.SetNonblock(w, true)
	n := 0
	if err == nil {
		n, err = unix.Write(w, payload)
	}
	_ = unix.Close(w)
	if err == nil && n != len(payload) {
		err = fmt.Errorf("environment is %d bytes, the pipe took %d", len(payload), n)
	}
	if err == nil {
		_, err = unix.FcntlInt(uintptr(r), unix.F_SETFD, 0) // the read end must survive exec
	}
	if err == nil {
		err = unix.Exec(exe, os.Args, append(visible, execEnvFD+"="+strconv.Itoa(r)))
	}
	_ = unix.Close(r)
	return fmt.Errorf("hide exec env: processes of this user can read the environment: %w", err)
}

// restoreExecEnv reads the environment the previous image sent and makes it the process
// environment again.
func restoreExecEnv(raw string) error {
	fd, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("restore exec env: %s=%q: %w", execEnvFD, raw, err)
	}
	f := os.NewFile(uintptr(fd), "exec-env")
	data, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("restore exec env: %w", err)
	}
	os.Clearenv()
	for _, kv := range strings.Split(string(data), "\x00") {
		if name, value, ok := strings.Cut(kv, "="); ok {
			if err := os.Setenv(name, value); err != nil {
				return fmt.Errorf("restore exec env: %s: %w", name, err)
			}
		}
	}
	return nil
}
