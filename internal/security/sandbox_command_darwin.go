//go:build darwin

package security

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// sandboxExecPath is the Seatbelt front end. It is deprecated in Apple's documentation but still
// ships and still enforces; it is the only unprivileged way to confine a child on macOS.
const sandboxExecPath = "/usr/bin/sandbox-exec"

func commandConfinementSupportedOS() bool { return true }
func networkIsolationSupportedOS() bool   { return true }

// ConfineCommand wraps the command in sandbox-exec with a profile that denies every file write
// except beneath the resolved writable roots and the few device nodes a shell needs, and denies
// every read and write of the protected paths (the keystore and the database, KOP-313).
func ConfineCommand(name string, args, env, writableRoots, protected []string) (string, []string, []string, error) {
	return confineCommandDarwin(name, args, env, writableRoots, protected, false)
}

// ConfineCommandNoNetwork is ConfineCommand plus kernel-level network isolation
// via Seatbelt (deny network*) so confined plugin scripts cannot open outbound
// or inbound sockets (KOP-85).
func ConfineCommandNoNetwork(name string, args, env, writableRoots, protected []string) (string, []string, []string, error) {
	return confineCommandDarwin(name, args, env, writableRoots, protected, true)
}

func confineCommandDarwin(name string, args, env, writableRoots, protected []string, denyNetwork bool) (string, []string, []string, error) {
	roots, err := resolveWritableRoots(writableRoots)
	if err != nil {
		return "", nil, nil, err
	}
	if _, err := os.Stat(sandboxExecPath); err != nil {
		return "", nil, nil, fmt.Errorf("confine: %s unavailable: %w", sandboxExecPath, err)
	}
	// Resolve the target now, so sandbox-exec runs an explicit binary.
	target, err := exec.LookPath(name)
	if err != nil {
		return "", nil, nil, fmt.Errorf("confine: resolve %s: %w", name, err)
	}
	// "--" ends sandbox-exec's own options, so an argument such as "-n" reaches the target.
	argv := append([]string{"-p", seatbeltProfile(roots, resolveProtectedPaths(protected), denyNetwork), "--", target}, args...)
	return sandboxExecPath, argv, env, nil
}

// seatbeltProfile allows everything except file writes, then re-allows writes beneath each root.
// In SBPL the later rule wins, so the allow list narrows the deny. When denyNetwork is true,
// all network operations (outbound and inbound sockets) are denied at the kernel boundary (KOP-85).
func seatbeltProfile(roots, protected []string, denyNetwork bool) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n")
	if denyNetwork {
		b.WriteString("(deny network*)\n")
	}
	b.WriteString("(deny file-write* (subpath \"/\"))\n(allow file-write*\n")
	for _, r := range roots {
		fmt.Fprintf(&b, "  (subpath %s)\n", sbplString(r))
	}
	b.WriteString("  (literal \"/dev/null\") (literal \"/dev/zero\") (literal \"/dev/tty\")\n")
	b.WriteString("  (subpath \"/dev/fd\") (regex #\"^/dev/ttys[0-9]+$\"))\n")
	// Seatbelt checks an unlink against the path removed, not its parent, so `rm -rf ../ws` run
	// inside ws would delete the root itself. Its contents stay deletable; the root does not.
	// (Landlock checks the parent, so on Linux this holds without a rule.)
	for _, r := range roots {
		fmt.Fprintf(&b, "(deny file-write-unlink (literal %s))\n", sbplString(r))
	}
	// The protected denies come last so that no root allow re-opens them. They name the resolved
	// path; a hard link made to the file is a new name, so link creation is denied too. A rename of
	// any parent directory would also give the file a new path, so every parent refuses a rename
	// or a removal. (Landlock gives those parents list-only access, so Linux needs no rule.)
	for _, p := range protected {
		for dir := filepath.Dir(p); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			fmt.Fprintf(&b, "(deny file-write-unlink (literal %s))\n", sbplString(dir))
		}
		fmt.Fprintf(&b, "(deny file-read* file-write* file-link (literal %s))\n", sbplString(p))
	}
	return b.String()
}

// sbplString quotes a path as an SBPL string literal. Without escaping, a quote in a directory
// name would end the literal and the rest of the name would be read as policy.
func sbplString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
