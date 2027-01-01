//go:build linux

package security

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unsafe"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/unix"
)

// Landlock enforcement on Linux.
//
// Landlock filesystem restrictions can only be installed on the *current*
// thread/process and are then inherited across execve. Go's exec.Cmd gives no
// hook that runs in the child between fork and exec, so a process cannot confine
// the children it spawns directly. The portable pattern is a re-exec shim: the
// child is launched as `/proc/self/exe <sentinel> -- <realcmd> <args...>`, that
// short-lived re-exec applies Landlock to itself, then execs the real target,
// which inherits the confinement. HandleLandlockReexec implements the shim side
// and must be invoked at process start before any command parsing.

// reexecSentinel is the first argument that marks a process as a Landlock
// re-exec shim. It is intentionally unlikely to collide with a real subcommand.
const reexecSentinel = "__kopos_landlock_exec"

// Env keys carrying the policy from the parent to the re-exec shim. The shim
// reads these (not flags) so the policy never appears in the target's argv.
const (
	envSandboxWorkspace = "ROBOTICUS_SANDBOX_WORKSPACE"
	envSandboxAllowed   = "ROBOTICUS_SANDBOX_ALLOWED" // newline-separated paths
	// envSandboxNoSharedTmp marks a ConfineCommand child: no /tmp grant, and no unconfined fallback.
	envSandboxNoSharedTmp = "ROBOTICUS_SANDBOX_NO_SHARED_TMP"
	// envSandboxProtected lists the paths a ConfineCommand child must not read (KOP-313).
	envSandboxProtected = "ROBOTICUS_SANDBOX_PROTECTED" // newline-separated paths
)

// envSandboxPrefix marks every shim policy variable. The shim removes them all before it execs
// the target, so the target's environment shows no ROBOTICUS_ name.
const envSandboxPrefix = "ROBOTICUS_SANDBOX_"

// landlockFileAccess are the rights the kernel accepts on a rule for a non-directory.
const landlockFileAccess = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
	unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV

// pathSep separates allowed paths in envSandboxAllowed. Newline cannot appear in
// a filesystem path component, so it is a safe in-band separator.
const pathSep = "\n"

// prSetNoNewPrivs is PR_SET_NO_NEW_PRIVS; required before landlock_restrict_self
// for an unprivileged process. Not exported by x/sys/unix as a prctl helper here.
const prSetNoNewPrivs = 38

// landlockABIVersion queries the kernel for the highest supported Landlock ABI
// version via landlock_create_ruleset(NULL, 0, LANDLOCK_CREATE_RULESET_VERSION).
// Returns (version, nil) on success, or a wrapped errno — notably ENOSYS when
// the syscall is absent (kernel < 5.13 or Landlock not compiled in).
func landlockABIVersion() (int, error) {
	ret, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET,
		0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0, fmt.Errorf("landlock: query ABI version: %w", errno)
	}
	return int(ret), nil
}

// accessByABI returns the filesystem access-rights mask the kernel actually
// understands at the given ABI version. Requesting an access bit the running
// kernel does not support makes landlock_add_rule fail with EINVAL, so the mask
// must be clamped to the detected ABI. New bits were added in later ABIs:
//
//	ABI 1: base rights (execute, read/write file, read dir, make/remove ...)
//	ABI 2: + REFER
//	ABI 3: + TRUNCATE
//	ABI 4: + IOCTL_DEV (net rights also appear but we restrict files only)
//
// We never *handle* an access we cannot enforce, and we never *allow* an access
// we did not handle, so clamping keeps both the ruleset and the per-path rules
// consistent at whatever ABI is present.
func accessByABI(abi int) (read, write uint64) {
	read = unix.LANDLOCK_ACCESS_FS_EXECUTE |
		unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR

	write = unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
		unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM

	if abi >= 2 {
		write |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		write |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 4 {
		read |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	return read, write
}

type linuxSandbox struct {
	cfg SandboxConfig
}

func newPlatformSandbox(cfg SandboxConfig) Sandbox {
	return &linuxSandbox{cfg: cfg}
}

// Available reports whether the running kernel supports Landlock at all.
func (s *linuxSandbox) Available() bool {
	v, err := landlockABIVersion()
	return err == nil && v > 0
}

// Apply rewrites cmd to run under the Landlock re-exec shim: the same roboticus
// binary is launched with the sentinel argument and the real command appended
// after "--"; the policy travels in the environment. The shim (HandleLandlockReexec)
// applies Landlock to itself and execs the real target, which inherits the
// confinement. On a kernel without Landlock the shim degrades to a plain exec,
// so wrapping is always safe.
func (s *linuxSandbox) Apply(cmd *exec.Cmd) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("sandbox: resolve self executable: %w", err)
	}

	// Resolve the target command to an absolute path now, while the parent is
	// still unconfined, so the shim execs an explicit binary rather than
	// re-running a PATH lookup under restrictions.
	target := cmd.Path
	if target == "" {
		target = cmd.Args[0]
	}

	// New argv: <self> <sentinel> -- <target> <original args...>.
	// cmd.Args[0] is the target's own argv[0]; preserve it for the child.
	rewritten := append([]string{self, reexecSentinel, "--", target}, cmd.Args[1:]...)
	cmd.Path = self
	cmd.Args = rewritten

	allowed := strings.Join(s.cfg.AllowedPaths, pathSep)
	base := cmd.Env
	if base == nil {
		base = os.Environ()
	}
	cmd.Env = append(base,
		envSandboxWorkspace+"="+s.cfg.WorkspaceDir,
		envSandboxAllowed+"="+allowed,
	)

	log.Debug().
		Str("workspace", s.cfg.WorkspaceDir).
		Int("allowed_paths", len(s.cfg.AllowedPaths)).
		Msg("Landlock re-exec shim configured for child process")
	return nil
}

// HandleLandlockReexec is the shim entry point. If the current process was
// launched as a Landlock re-exec child (argv[1] == sentinel), it applies the
// inherited policy to itself and execs the real target — this call never
// returns on success. Otherwise it returns immediately and is a no-op, so it is
// safe to invoke unconditionally at the very start of main().
func HandleLandlockReexec() {
	if len(os.Args) < 2 || os.Args[1] != reexecSentinel {
		return
	}
	// Layout: <self> <sentinel> -- <target> <args...>
	if len(os.Args) < 4 || os.Args[2] != "--" {
		fmt.Fprintln(os.Stderr, "landlock shim: malformed re-exec invocation")
		os.Exit(127)
	}
	target := os.Args[3]
	argv := os.Args[3:] // argv[0] = target's own argv[0]

	workspace := os.Getenv(envSandboxWorkspace)
	var allowed, protected []string
	if raw := os.Getenv(envSandboxAllowed); raw != "" {
		allowed = strings.Split(raw, pathSep)
	}
	if raw := os.Getenv(envSandboxProtected); raw != "" {
		protected = strings.Split(raw, pathSep)
	}
	confineChild := os.Getenv(envSandboxNoSharedTmp) != ""
	targetEnv := withoutShimPolicy(os.Environ())

	// A ConfineCommand child gets exactly its roots and must never fall back to an unconfined exec:
	// its parent already refused when Landlock was missing, so an error here is a real failure.
	if confineChild {
		if err := applyLandlockWritable(append(allowed, workspace), protected); err != nil {
			fmt.Fprintf(os.Stderr, "landlock shim: %v\n", err)
			os.Exit(126)
		}
		if err := unix.Exec(target, argv, targetEnv); err != nil {
			fmt.Fprintf(os.Stderr, "landlock shim: exec %s: %v\n", target, err)
			os.Exit(127)
		}
	}

	if err := ApplyLandlock(workspace, allowed); err != nil {
		// ENOSYS / unsupported ABI: the kernel cannot enforce Landlock. Degrade
		// to an unconfined exec rather than failing the child outright, matching
		// the warn-UNCONFINED posture on platforms without a sandbox. Any other
		// error is a real enforcement failure and must abort — running the target
		// unconfined when confinement was demanded would be a silent security
		// downgrade.
		if errors.Is(err, unix.ENOSYS) {
			log.Warn().Err(err).Msg("Landlock unsupported on this kernel, child runs UNCONFINED")
		} else {
			fmt.Fprintf(os.Stderr, "landlock shim: %v\n", err)
			os.Exit(126)
		}
	}

	// Confinement (if applied) is inherited across execve.
	if err := unix.Exec(target, argv, targetEnv); err != nil {
		fmt.Fprintf(os.Stderr, "landlock shim: exec %s: %v\n", target, err)
		os.Exit(127)
	}
}

// withoutShimPolicy drops the shim policy variables from env.
func withoutShimPolicy(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, envSandboxPrefix) {
			out = append(out, kv)
		}
	}
	return out
}

// ApplyLandlock installs Landlock filesystem restrictions on the current process.
// Policy: the whole filesystem is read+execute only; /tmp, the workspace, and
// each configured allowed path get read+write. Restrictions are inherited across
// execve, so the caller typically execs the real target immediately afterward.
//
// On a kernel without Landlock the create_ruleset / restrict_self syscalls
// return ENOSYS; that errno is wrapped with %w so callers can errors.Is it and
// degrade gracefully instead of treating "kernel too old" as a hard failure.
func ApplyLandlock(workspace string, allowedPaths []string) error {
	writable := append([]string{"/tmp"}, allowedPaths...)
	if workspace != "" {
		writable = append(writable, workspace)
	}
	return applyLandlockWritable(writable, nil)
}

func commandConfinementSupportedOS() bool { return true }
func networkIsolationSupportedOS() bool   { return false }

// ConfineCommandNoNetwork fails closed on Linux until seccomp/netns network
// isolation is implemented (KOP-85).
func ConfineCommandNoNetwork(_ string, _, _, _, _ []string) (string, []string, []string, error) {
	return "", nil, nil, fmt.Errorf("confine: %w (linux)", ErrNetworkIsolationUnsupported)
}

// ConfineCommand runs the command under the Landlock re-exec shim with exactly writableRoots
// writable (no /tmp). Unlike Apply it refuses on a kernel without Landlock rather than letting the
// shim degrade to an unconfined exec.
func ConfineCommand(name string, args, env, writableRoots, protected []string) (string, []string, []string, error) {
	roots, err := resolveWritableRoots(writableRoots)
	if err != nil {
		return "", nil, nil, err
	}
	if v, err := landlockABIVersion(); err != nil || v < 1 {
		return "", nil, nil, fmt.Errorf("confine: Landlock unavailable on this kernel (abi=%d): %w", v, err)
	}
	self, err := os.Executable()
	if err != nil {
		return "", nil, nil, fmt.Errorf("confine: resolve self executable: %w", err)
	}
	target, err := exec.LookPath(name)
	if err != nil {
		return "", nil, nil, fmt.Errorf("confine: resolve %s: %w", name, err)
	}
	if env == nil {
		env = os.Environ()
	}
	// Shim layout, as Apply builds it: <self> <sentinel> -- <target> <args...>.
	argv := append([]string{reexecSentinel, "--", target}, args...)
	env = append(append([]string(nil), env...),
		envSandboxWorkspace+"="+roots[0],
		envSandboxAllowed+"="+strings.Join(roots[1:], pathSep),
		envSandboxNoSharedTmp+"=1",
		envSandboxProtected+"="+strings.Join(resolveProtectedPaths(protected), pathSep),
	)
	return self, argv, env, nil
}

// applyLandlockWritable installs Landlock on the current process: the whole filesystem read and
// execute only, each path in writable read-write, and the protected paths neither. Landlock has no
// deny rule, so each grant is split around the protected paths (splitAroundProtected). A failed
// split is fatal: granting the whole root instead would grant the protected paths.
func applyLandlockWritable(writable, protected []string) error {
	abi, err := landlockABIVersion()
	if err != nil {
		return err // wrapped; ENOSYS distinguishable via errors.Is
	}
	if abi < 1 {
		return fmt.Errorf("landlock: unusable ABI version %d: %w", abi, unix.ENOSYS)
	}
	readAccess, writeAccess := accessByABI(abi)
	allAccess := readAccess | writeAccess

	// PR_SET_NO_NEW_PRIVS is required before restrict_self for an unprivileged
	// process; without it landlock_restrict_self fails with EPERM.
	if errno := unix.Prctl(prSetNoNewPrivs, 1, 0, 0, 0); errno != nil {
		return fmt.Errorf("landlock: prctl(NO_NEW_PRIVS): %w", errno)
	}

	attr := unix.LandlockRulesetAttr{Handled_access_fs: allAccess}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET,
		uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return fmt.Errorf("landlock: create_ruleset: %w", errno)
	}
	rulesetFd := int(fd)
	defer func() { _ = unix.Close(rulesetFd) }()

	// Whole filesystem: read + execute only.
	rootPlan, err := splitAroundProtected("/", protected)
	if err != nil {
		return fmt.Errorf("landlock: %w", err)
	}
	for _, g := range rootPlan {
		if err := addPathRule(rulesetFd, g.Path, grantAccess(g, readAccess)); err != nil {
			log.Warn().Err(err).Str("path", g.Path).Msg("landlock: failed to add read rule, continuing")
		}
	}
	// A shell redirects to these on almost every command; the Seatbelt profile allows them too.
	for _, dev := range []string{"/dev/null", "/dev/zero", "/dev/tty"} {
		if err := addPathRule(rulesetFd, dev, allAccess); err != nil {
			log.Debug().Err(err).Str("path", dev).Msg("landlock: device not granted")
		}
	}
	for _, p := range writable {
		if p == "" {
			continue
		}
		plan, err := splitAroundProtected(p, protected)
		if err != nil {
			return fmt.Errorf("landlock: %w", err)
		}
		for _, g := range plan {
			if err := addPathRule(rulesetFd, g.Path, grantAccess(g, allAccess)); err != nil {
				// A missing writable root is not fatal: the path may not exist on this
				// host. Log and continue so confinement still applies to the rest.
				log.Warn().Err(err).Str("path", g.Path).Msg("landlock: failed to add writable path rule, continuing")
			}
		}
	}

	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF,
		uintptr(rulesetFd), 0, 0); errno != 0 {
		return fmt.Errorf("landlock: restrict_self: %w", errno)
	}
	return nil
}

// grantAccess is the access for one rule of a split plan: listing only for an ancestor of a
// protected path, the full access otherwise.
func grantAccess(g pathGrant, full uint64) uint64 {
	if g.ListOnly {
		return unix.LANDLOCK_ACCESS_FS_READ_DIR
	}
	return full
}

// addPathRule grants the given access rights beneath path by opening it O_PATH
// and registering a LANDLOCK_RULE_PATH_BENEATH rule.
func addPathRule(rulesetFd int, path string, access uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = unix.Close(fd) }()

	// The kernel rejects a rule on a non-directory that carries directory rights (EINVAL). A split
	// plan grants single files beside a protected one, so keep only the file rights for those.
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		access &= landlockFileAccess
	}

	rule := unix.LandlockPathBeneathAttr{
		Allowed_access: access,
		Parent_fd:      int32(fd),
	}
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE,
		uintptr(rulesetFd), unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 {
		return fmt.Errorf("add_rule %s: %w", path, errno)
	}
	return nil
}
