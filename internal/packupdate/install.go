// Package packupdate installs and versions the product-knowledge pack independently of
// the code release: the pack is a separately-versioned artifact fetched and unpacked into
// the instance's product-knowledge dir, so the running agent's knowledge can be refreshed
// without a binary upgrade.
package packupdate

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"roboticus/internal/archive"
	"roboticus/internal/update"
)

// ManifestRelPath is the manifest's path inside both the pack tarball and the installed
// pack dir. It is the marker that identifies a valid pack tree.
const ManifestRelPath = "docs/product-knowledge/manifest.json"

// InstallFromTarball verifies tarballPath against expectedSHA256, extracts it (traversal-
// safe) into a staging dir, requires it to carry a pack manifest with a pack_version, and
// only then atomically replaces destDir with the new tree. The previous install is kept
// intact until the swap succeeds and is restored if the swap fails, so a corrupt, tampered,
// or truncated download can never leave a half-written or missing pack. Returns the newly
// installed pack version.
func InstallFromTarball(tarballPath, expectedSHA256, destDir string) (string, error) {
	if err := update.VerifyChecksum(tarballPath, expectedSHA256); err != nil {
		return "", fmt.Errorf("verify pack: %w", err)
	}

	parent := filepath.Dir(destDir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("prepare pack dir: %w", err)
	}
	staging, err := os.MkdirTemp(parent, ".pack-stage-*")
	if err != nil {
		return "", fmt.Errorf("stage pack: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	ex := archive.Extractor{Kind: "product knowledge pack", Mode: func(string) fs.FileMode { return 0o644 }}
	if err := ex.TarGz(tarballPath, staging); err != nil {
		return "", fmt.Errorf("extract pack: %w", err)
	}

	version, err := readManifestVersion(filepath.Join(staging, ManifestRelPath))
	if err != nil {
		return "", fmt.Errorf("invalid pack (%s): %w", ManifestRelPath, err)
	}

	// Atomic swap: move the current install aside, move staging into place, then drop the
	// old copy. Restore the old copy if the final rename fails, so destDir is never left
	// empty or partial.
	backup := destDir + ".old"
	_ = os.RemoveAll(backup)
	hadExisting := false
	if _, statErr := os.Stat(destDir); statErr == nil {
		if err := os.Rename(destDir, backup); err != nil {
			return "", fmt.Errorf("stage swap: %w", err)
		}
		hadExisting = true
	}
	if err := os.Rename(staging, destDir); err != nil {
		if hadExisting {
			_ = os.Rename(backup, destDir)
		}
		return "", fmt.Errorf("install pack: %w", err)
	}
	_ = os.RemoveAll(backup)
	return version, nil
}

// InstalledVersion returns the pack_version of the pack installed at destDir, or "" when
// no valid pack is installed there.
func InstalledVersion(destDir string) string {
	v, err := readManifestVersion(filepath.Join(destDir, ManifestRelPath))
	if err != nil {
		return ""
	}
	return v
}

func readManifestVersion(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var m struct {
		PackVersion string `json:"pack_version"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return "", fmt.Errorf("parse manifest: %w", err)
	}
	if m.PackVersion == "" {
		return "", fmt.Errorf("manifest has no pack_version")
	}
	return m.PackVersion, nil
}
