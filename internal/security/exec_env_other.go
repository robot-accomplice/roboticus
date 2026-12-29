//go:build !unix

package security

// HideExecEnv is a no-op where the kernel does not expose a process's exec-time environment
// the same way. See exec_env_unix.go.
func HideExecEnv() error { return nil }
