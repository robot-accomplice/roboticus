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

// execEnvFD names the inherited descriptor that carries the full environment across the re-exec.
// The ROBOTICUS_ prefix keeps it out of every child environment (ChildEnv).
const execEnvFD = "ROBOTICUS_EXEC_ENV_FD"

// HideExecEnv keeps secrets out of the environment block that the kernel shows to other
// processes of the same user. macOS returns that block through sysctl kern.procargs2, and Linux
// through /proc/<pid>/environ. It is the block from exec time: os.Unsetenv does not change it, and
// no Seatbelt rule blocks the sysctl without breaking ordinary commands. So a confined child could
// read ROBOTICUS_MASTER_KEY or a provider key from its parent (KOP-313).
//
// The first call re-execs the binary with only the ChildEnv allowlist in its environment and
// sends the full environment through an inherited descriptor (execEnvChannel). The new image calls
// HideExecEnv again, reads the descriptor and restores every variable with os.Setenv, so the process sees what it was started with.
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
	r, err := execEnvChannel([]byte(strings.Join(full, "\x00")))
	if err == nil {
		err = unix.Exec(exe, os.Args, append(visible, execEnvFD+"="+strconv.Itoa(r)))
		_ = unix.Close(r)
	}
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
