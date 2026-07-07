package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
)

// installMarker records where an installer placed the roboticus binary. Under the
// "trust the invocation, not a persisted hint" model the marker is ADVISORY: it is used
// only to DETECT drift between where the installer put the binary and where the running
// process actually is (see RecordedInstallPath), never to authoritatively resolve a
// privileged path. A service install trusts the executable the operator invoked, not a
// user-writable marker — otherwise a locally-planted marker could redirect the service
// binary. This is what closes the trust boundary flagged during F10 unit-1/2 review.
type installMarker struct {
	Path string `json:"path"`
}

// InstallMarkerPath is the on-disk marker the installers write: ~/.roboticus/install_path.json.
func InstallMarkerPath() string {
	return filepath.Join(ConfigDir(), "install_path.json")
}

// ManagedBinaryPath returns the trusted path of the running roboticus binary: the
// symlink-resolved current executable. Both the service registration and the self-updater
// key off the binary the operator actually invoked — which is what closes the planted-marker
// trust boundary, because the privileged `service install` path never reads the user-writable
// marker. Returns "" only if os.Executable() itself fails (near-impossible), so callers can
// leave a path unset rather than pin a bogus value.
//
// Convergence note: service-install and self-update agree because both resolve os.Executable();
// this relies on F9 install-in-place landing upgrades at the same location the operator ran
// `service install` from. That is the installers' documented behavior, not enforced here — the
// advisory drift warning in the self-updater flags the case where it doesn't hold.
func ManagedBinaryPath() string {
	return managedBinaryPath(os.Executable)
}

func managedBinaryPath(execFn func() (string, error)) string {
	exe, err := execFn()
	if err != nil || exe == "" {
		return ""
	}
	// Resolve symlinks so the service Executable and the self-updater's replace target
	// (which also EvalSymlinks os.Executable) are the same real file, not link vs. target.
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}

// RecordedInstallPath returns the binary location the installer recorded in the marker,
// or "" if the marker is absent or invalid. ADVISORY ONLY — used to detect drift between
// the installer's recorded location and the running executable (ManagedBinaryPath); it is
// never the authoritative source for a privileged path, because the marker is user-writable
// state. The recorded path must be absolute, a regular file that still exists, and is
// symlink-resolved for a like-for-like comparison with ManagedBinaryPath.
func RecordedInstallPath() string {
	return readInstallMarker(InstallMarkerPath())
}

func readInstallMarker(markerPath string) string {
	data, err := os.ReadFile(markerPath)
	if err != nil {
		if !os.IsNotExist(err) {
			// The marker's one remaining job is the drift warning; a corrupt or
			// unreadable marker (perms, I/O) must not silently disable it.
			log.Warn().Err(err).Str("marker", markerPath).Msg("install marker unreadable; drift detection disabled")
		}
		return ""
	}
	var m installMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return ""
	}
	p := strings.TrimSpace(m.Path)
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return p
}
