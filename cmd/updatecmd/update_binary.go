// Code organization: this file is part of package updatecmd, split from
// update.go by responsibility to honor the ~500-line file cap.

package updatecmd

import (
	"context"
	"fmt"
	"io"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/update"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// binaryName returns the expected release artifact name for the current platform.
func binaryName() string {
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	return fmt.Sprintf("roboticus-%s-%s%s", runtime.GOOS, runtime.GOARCH, suffix)
}

// findAssetURL locates the download URL for a named asset in a release.
func findAssetURL(rel LatestRelease, name string) (string, error) {
	asset, err := findAsset(rel, name)
	if err != nil {
		return "", err
	}
	return asset.BrowserDownloadURL, nil
}

func findAsset(rel LatestRelease, name string) (ReleaseAsset, error) {
	for _, a := range rel.Assets {
		if a.Name == name {
			return a, nil
		}
	}
	return ReleaseAsset{}, fmt.Errorf("release %s missing required asset %q", rel.TagName, name)
}

// updateDownloader builds the download core (internal/update) with the CLI's
// HTTP client, retry schedule, and warn output. updateDownloadRetryWarning is
// read at call time so tests that swap it still silence the warnings.
func updateDownloader() *update.Downloader {
	return &update.Downloader{
		Client:      UpdateDownloadHTTPClient,
		RetryDelays: updateDownloadRetryDelays,
		Warn:        updateDownloadRetryWarning,
	}
}

// downloadFile fetches a URL into a temp file and returns its path.
func downloadFile(ctx context.Context, url string) (string, error) {
	return updateDownloader().Download(ctx, url)
}

func downloadReleaseAsset(ctx context.Context, asset ReleaseAsset) (string, error) {
	sources := []update.Source{{URL: asset.BrowserDownloadURL, Display: asset.BrowserDownloadURL}}
	if asset.APIURL != "" {
		header := make(http.Header)
		header.Set("Accept", "application/octet-stream")
		sources = append(sources, update.Source{URL: asset.APIURL, Header: header, Display: asset.APIURL})
	}
	return updateDownloader().FromSources(ctx, sources)
}

// performUpdate downloads the latest release, verifies its checksum, and replaces
// the running binary.
// downloadAndVerifyReleaseChecksums fetches SHA256SUMS.txt from the release,
// verifies its detached Ed25519 signature (SHA256SUMS.txt.sig) whenever the
// binary has a pinned release public key (KOP-427), and parses the checksum map.
// Shared across binary and runtime archive updates so every release asset
// passes the same authenticity gate.
func downloadAndVerifyReleaseChecksums(ctx context.Context, rel LatestRelease, announce bool) (map[string]string, error) {
	checksumAsset, err := findAsset(rel, "SHA256SUMS.txt")
	if err != nil {
		return nil, fmt.Errorf("release %s missing SHA256SUMS.txt: %w", rel.TagName, err)
	}
	if announce {
		cmdutil.PrintStep("Downloading checksums")
	}
	checksumPath, err := downloadReleaseAsset(ctx, checksumAsset)
	if err != nil {
		return nil, fmt.Errorf("failed to download checksums: %w", err)
	}
	defer func() { _ = os.Remove(checksumPath) }()

	if strings.TrimSpace(update.PinnedReleasePublicKeyHex) != "" {
		sigAsset, sigErr := findAsset(rel, update.ChecksumSignatureAssetName)
		if sigErr != nil {
			return nil, fmt.Errorf("release %s missing %s (signed updates required): %w", rel.TagName, update.ChecksumSignatureAssetName, sigErr)
		}
		sigPath, dlErr := downloadReleaseAsset(ctx, sigAsset)
		if dlErr != nil {
			return nil, fmt.Errorf("failed to download %s: %w", update.ChecksumSignatureAssetName, dlErr)
		}
		defer func() { _ = os.Remove(sigPath) }()
		if err := update.VerifyChecksumFileSignatureIfPinned(checksumPath, sigPath); err != nil {
			return nil, fmt.Errorf("release signature verification failed: %w", err)
		}
		if announce {
			cmdutil.PrintStep("Release signature verified")
		}
	}

	checksums, err := update.ParseChecksumFile(checksumPath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse checksums: %w", err)
	}
	return checksums, nil
}

func performUpdate(ctx context.Context, rel LatestRelease, skipConfirm bool) error {
	name := binaryName()

	// Locate binary asset.
	binaryAsset, err := findAsset(rel, name)
	if err != nil {
		return err
	}

	// Ensure SHA256SUMS.txt exists before prompting the user.
	if _, err := findAsset(rel, "SHA256SUMS.txt"); err != nil {
		return fmt.Errorf("release %s missing SHA256SUMS.txt: %w", rel.TagName, err)
	}

	if !skipConfirm {
		if !cmdutil.Confirm(os.Stdin, os.Stdout, fmt.Sprintf("Update to %s?", rel.TagName), false) {
			cmdutil.PrintNote("Update cancelled.")
			return nil
		}
	}

	checksums, err := downloadAndVerifyReleaseChecksums(ctx, rel, true)
	if err != nil {
		return err
	}
	expectedHash, ok := checksums[name]
	if !ok {
		return fmt.Errorf("SHA256SUMS.txt has no entry for %s", name)
	}

	// Download binary.
	cmdutil.PrintStep("Downloading %s", name)
	binaryPath, err := downloadReleaseAsset(ctx, binaryAsset)
	if err != nil {
		return fmt.Errorf("failed to download binary: %w", err)
	}
	defer func() { _ = os.Remove(binaryPath) }()

	// Verify checksum.
	if err := update.VerifyChecksum(binaryPath, expectedHash); err != nil {
		return fmt.Errorf("binary verification failed: %w", err)
	}
	cmdutil.PrintStep("Checksum verified")

	// Make executable.
	if err := os.Chmod(binaryPath, 0o755); err != nil {
		return fmt.Errorf("failed to set permissions: %w", err)
	}

	// Replace the running binary atomically.
	execPath, err := updateExecPathFunc()
	if err != nil {
		return fmt.Errorf("failed to determine executable path: %w", err)
	}

	// Move the downloaded binary into the same directory as the current binary,
	// then replace it. Same-filesystem rename is required for atomicity.
	//
	// OS boundary: on Unix, a running binary can be os.Rename()'d over in place
	// — the kernel keeps the old inode alive for the running process while the
	// new file takes the name. Windows does NOT allow that: a running .exe
	// holds an exclusive write lock and a direct rename over it fails with
	// "The process cannot access the file because it is being used by another
	// process." Windows *does* allow renaming the running exe itself (the lock
	// is on the open handle, not the directory entry), so the canonical
	// Windows dance is: move running exe aside (→ <path>.old), move staged exe
	// into place, schedule .old for delete-on-reboot. That platform-specific
	// dance lives in replaceRunningBinary (see update_unix.go /
	// update_windows.go). Previously this code path used a bare os.Rename
	// everywhere, which is why the v1.0.6 architecture audit flagged Windows
	// self-update as pre-release broken.
	destDir := filepath.Dir(execPath)
	stagePath := filepath.Join(destDir, ".roboticus-update-staging")
	if err := copyFile(binaryPath, stagePath); err != nil {
		return fmt.Errorf("failed to stage update: %w", err)
	}
	if err := os.Chmod(stagePath, 0o755); err != nil {
		_ = os.Remove(stagePath)
		return fmt.Errorf("failed to set permissions on staged binary: %w", err)
	}
	if err := replaceRunningBinary(stagePath, execPath); err != nil {
		_ = os.Remove(stagePath)
		return fmt.Errorf("failed to replace binary: %w", err)
	}
	// #3a: the fresh-inode atomic replace is launchable on most setups, but make the
	// "produce an OS-launchable binary on the target platform" guarantee explicit —
	// re-sign on macOS (code-signing-cache safety) and SELinux-relabel on Linux (else
	// systemd kills it 203/EXEC). Best-effort; never fails a completed update.
	ensureBinaryLaunchable(execPath)

	// F10: the install marker records where the installer put the binary. If this
	// in-place update landed at a DIFFERENT path than the recorded install location,
	// the service (registered against one path) and the binary may have drifted — warn
	// so the operator can reconcile (reinstall the service). Advisory only: the marker
	// is never trusted to redirect anything, only to flag a mismatch.
	if rec := core.RecordedInstallPath(); installPathDrifted(rec, execPath) {
		cmdutil.PrintWarn("updated binary at %s differs from the installer-recorded path %s; if you run roboticus as a service, reinstall it so its registered path matches", execPath, rec)
	}

	cmdutil.PrintOK("Updated to %s", rel.TagName)
	return nil
}

// installPathDrifted reports whether the installer-recorded path names a DIFFERENT real
// file than the just-updated executable — used only for an advisory warning. It compares
// by file IDENTITY (os.SameFile: device+inode), so a case-only difference (Windows is
// case-insensitive) or any path-form difference for the SAME file does not false-positive.
func installPathDrifted(recorded, execPath string) bool {
	if recorded == "" || execPath == "" || recorded == execPath {
		return false
	}
	ri, err := os.Stat(recorded)
	if err != nil {
		return false
	}
	ei, err := os.Stat(execPath)
	if err != nil {
		return false
	}
	return !os.SameFile(ri, ei)
}

// copyFile copies src to dst using read+write (works across filesystems).
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// --- Commands ---
