package security

import (
	"errors"
	"path/filepath"
)

// ConfineCommand (one implementation per platform) rewrites a command so that it can write only
// beneath writableRoots. It is the confinement for commands whose text the MODEL writes, which is
// why it differs from Sandbox.Apply in three ways:
//
//   - It returns an error instead of degrading. The caller must not run the command when
//     confinement is unavailable; an unconfined run is the failure this exists to prevent.
//   - It never grants the shared /tmp. A caller that wants scratch space sets TMPDIR inside a root.
//   - It is a pure rewrite of (name, args, env), applied before the command reaches a
//     ProcessRunner, so a failure stops the command rather than being logged past.
//
// It exists because on 2026-09-30 a soak cron turn ran a model-written rm through the bash tool
// and deleted every file in the agent's instance home, and on 2026-09-15 another ran
// `rm -rf /tmp/* /var/tmp/*` on the host. The bash tool confined only its cwd argument, never the
// command text.

// ErrConfinementUnsupported is returned by ConfineCommand on platforms that lack
// OS-level command confinement (such as Windows).
var ErrConfinementUnsupported = errors.New("command confinement is not supported on this platform")

// ErrNetworkIsolationUnsupported is returned by ConfineCommandNoNetwork on
// platforms without unprivileged kernel network isolation (KOP-85).
var ErrNetworkIsolationUnsupported = errors.New("network isolation for confined commands is not supported on this platform")

// CommandConfinementSupported reports whether the host OS supports command
// confinement for model-written shell commands. Exposed as a var so cross-platform
// tests can simulate unsupported hosts without weakenings in production (#245).
var CommandConfinementSupported = commandConfinementSupportedOS

// NetworkIsolationSupported reports whether the host OS supports unprivileged
// kernel network isolation for confined child processes (macOS Seatbelt; KOP-85).
var NetworkIsolationSupported = networkIsolationSupportedOS

// BashAvailable reports whether the bash tool can run under the current sandbox
// posture without weakening confinement: true when confinement is supported on
// this OS or the operator explicitly opted out (confine_bash = false).
func BashAvailable(confineBash bool) bool {
	return !confineBash || CommandConfinementSupported()
}

// errNoWritableRoots refuses a confinement that would allow nothing. An empty allowlist either
// denies every write (so bash breaks in a way that looks like a bug) or, on a lax implementation,
// allows every write; neither is a policy anyone chose.
var errNoWritableRoots = errors.New("confine: no existing writable root")

// resolveWritableRoots returns the roots that exist, symlinks resolved, duplicates removed.
// Resolution matters on macOS, where Seatbelt matches resolved paths and temp dirs sit behind the
// /var -> /private/var link. A root that does not exist is skipped, not fatal: an allowed path can
// be absent on this host.
func resolveWritableRoots(roots []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, r := range roots {
		if r == "" {
			continue
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil || seen[resolved] {
			continue
		}
		seen[resolved] = true
		out = append(out, resolved)
	}
	if len(out) == 0 {
		return nil, errNoWritableRoots
	}
	return out, nil
}

// resolveProtectedPaths returns the protected paths absolute and resolved, duplicates removed.
// A protected file may not exist yet (a WAL file appears with the first write), so only its
// parent is resolved when the file itself is absent. A path whose parent does not exist is kept
// as given: nothing can be read there now, and the rule costs nothing.
func resolveProtectedPaths(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(abs)
		if err != nil {
			if dir, derr := filepath.EvalSymlinks(filepath.Dir(abs)); derr == nil {
				resolved = filepath.Join(dir, filepath.Base(abs))
			} else {
				resolved = abs
			}
		}
		if !seen[resolved] {
			seen[resolved] = true
			out = append(out, resolved)
		}
	}
	return out
}
