package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// installMarker records where the managed roboticus binary was installed. It is
// the single source of truth that the service registration, the self-updater, and
// both installers (install.ps1 / install.sh) resolve through, instead of three
// independent os.Executable()/hardcoded resolutions that can drift and shadow each
// other on PATH (Windows install audit, F10).
type installMarker struct {
	Path string `json:"path"`
}

// InstallMarkerPath is the on-disk marker the installers write and ManagedBinaryPath
// reads: ~/.roboticus/install_path.json.
func InstallMarkerPath() string {
	return filepath.Join(ConfigDir(), "install_path.json")
}

// ManagedBinaryPath returns the canonical path of the installed roboticus binary.
// It prefers the install marker and falls back to the symlink-resolved current
// executable when no valid marker exists — so behavior is identical to os.Executable()
// on a marker-less install, while a marker (once an installer has written one) gives
// the service and updater a single agreed path.
//
// Scope: unit-1 wires only the service registration. The self-updater
// (cmd/updatecmd) still resolves via os.Executable() until unit-3 routes it through
// here too; until then, on a machine where a marker path differs from the running
// process's os.Executable() the two can still diverge. The marker is user-writable
// state — unit-2/3 restrict writes to the installer and validate the marker path
// against the expected install root before trusting it for an elevated service install.
func ManagedBinaryPath() string {
	return managedBinaryPath(InstallMarkerPath(), os.Executable)
}

func managedBinaryPath(markerPath string, execFn func() (string, error)) string {
	if p := readInstallMarker(markerPath); p != "" {
		return p
	}
	exe, err := execFn()
	if err != nil || exe == "" {
		// Could not resolve the running executable (near-impossible in practice).
		// Return "" so the caller leaves the path unset and surfaces it, rather than
		// pinning a bogus "" that the service manager would silently reinterpret.
		return ""
	}
	// Match the self-updater's EvalSymlinks resolution so the service path and the
	// self-update replace target are the same real file, not a symlink vs. its target.
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}

// readInstallMarker returns the marker's path only when the file parses AND names an
// absolute path to a regular file that still exists — otherwise "" so the caller falls
// back. Each guard is load-bearing: a relative path resolves against the installer's
// cwd but breaks when the service later runs from "/"; a directory can't be executed;
// a stale marker (removed binary) must never win over the real executable. The path is
// symlink-resolved so the registered service Executable and the self-updater's replace
// target (which EvalSymlinks os.Executable) are the SAME real file.
func readInstallMarker(markerPath string) string {
	data, err := os.ReadFile(markerPath)
	if err != nil {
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
