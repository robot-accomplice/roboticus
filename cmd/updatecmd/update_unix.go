//go:build !windows

package updatecmd

import (
	"os"
	"os/exec"

	"roboticus/internal/core"
	"runtime"
	"strings"

	"github.com/rs/zerolog/log"
)

// replaceRunningBinary installs stagePath at execPath.
//
// On Unix, a running binary can be os.Rename()'d over in place: the kernel
// keeps the old inode alive for the running process (by virtue of the open
// file handle), while the new file takes the directory entry. Subsequent
// invocations of the binary path pick up the new file. This is the
// canonical atomic-swap pattern for Unix self-update flows.
//
// (The Windows counterpart has to do a rename-current-to-.old dance
// instead — see update_windows.go.)
func replaceRunningBinary(stagePath, execPath string) error {
	return os.Rename(stagePath, execPath)
}

// ensureBinaryLaunchable makes a freshly-replaced binary launchable by the platform's
// service manager (#3a: "the deploy must produce an OS-launchable binary on the target
// platform"). Best-effort: a failure is logged, never fatal — the binary is usually
// already launchable (the atomic rename gives a fresh inode) and the platform tool may
// be absent.
//
//   - macOS: re-sign ad-hoc (codesign --force --sign -). A binary replaced under a
//     running launchd-managed service can hit a poisoned code-signing cache for the
//     path (launchd then crash-loops with OS_REASON_CODESIGNING); a fresh signature
//     (new cdhash) invalidates the cache. This is belt-and-suspenders on top of the
//     fresh-inode rename, and the in-place fixup the operator's manual re-sign proved.
//   - Linux: restore the SELinux file context (restorecon) so systemd can exec it — a
//     binary that arrived with a /tmp (user_tmp_t) or otherwise wrong context is killed
//     203/EXEC. No-op when SELinux/restorecon is absent.
func ensureBinaryLaunchable(path string) {
	switch runtime.GOOS {
	case "darwin":
		if out, err := exec.Command(core.ResolveSystemBinary("codesign"), "--force", "--sign", "-", path).CombinedOutput(); err != nil {
			log.Warn().Err(err).Str("path", path).Str("out", strings.TrimSpace(string(out))).
				Msg("post-update ad-hoc re-sign failed; the binary may still launch via the fresh-inode rename")
		}
	case "linux":
		if _, err := exec.LookPath("restorecon"); err != nil {
			return // no SELinux tooling; nothing to relabel
		}
		if out, err := exec.Command(core.ResolveSystemBinary("restorecon"), path).CombinedOutput(); err != nil {
			log.Warn().Err(err).Str("path", path).Str("out", strings.TrimSpace(string(out))).
				Msg("post-update SELinux restorecon failed; the binary may fail to exec under a confined systemd unit (203/EXEC)")
		}
	}
}
