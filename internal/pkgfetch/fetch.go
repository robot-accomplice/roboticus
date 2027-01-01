// Package pkgfetch downloads and extracts a remote source archive (tar.gz or zip)
// into a temporary directory and resolves the package subdirectory. It centralizes
// the security guards shared by plugin install and app install: a download size
// cap, a decompressed-size cap (zip/tar-bomb guard), and path-traversal protection.
package pkgfetch

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// MaxDownloadBytes caps the compressed source download.
	MaxDownloadBytes = 100 << 20 // 100 MiB
	// MaxExtractBytes caps total DECOMPRESSED output across all entries — the
	// zip/tar-bomb guard (a tiny archive can inflate to gigabytes).
	MaxExtractBytes = 500 << 20 // 500 MiB
)

// FetchAndExtract downloads sourceURL (a .tar.gz, else treated as zip), extracts
// it under a temp directory, and returns the directory containing one of
// manifestNames — resolving an optional subdir and GitHub's single-root wrapper.
// The returned cleanup removes the temp directory; callers must call it.
func FetchAndExtract(ctx context.Context, sourceURL, subdir string, manifestNames []string) (string, func(), error) {
	tmpDir, err := os.MkdirTemp("", "roboticus-pkg-source-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }

	archivePath := filepath.Join(tmpDir, "source")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		cleanup()
		return "", func() {}, fmt.Errorf("download source: status %d", resp.StatusCode)
	}

	out, err := os.Create(archivePath)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	n, err := io.Copy(out, io.LimitReader(resp.Body, MaxDownloadBytes+1))
	if err != nil {
		_ = out.Close()
		cleanup()
		return "", func() {}, err
	}
	if n > MaxDownloadBytes {
		_ = out.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("source exceeds %d-byte download cap", int64(MaxDownloadBytes))
	}
	if err := out.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}

	extractDir := filepath.Join(tmpDir, "extract")
	if err := ExtractArchive(archivePath, extractDir, sourceURL); err != nil {
		cleanup()
		return "", func() {}, err
	}

	sourceDir, err := resolveSourceDir(extractDir, subdir, manifestNames)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	return sourceDir, cleanup, nil
}

// ExtractArchive extracts archive into dest with the package-archive guards: no path traversal, no
// links, and at most MaxExtractBytes decompressed. name picks the format: a .tar.gz or .tgz suffix is a
// gzip tarball, anything else is a zip.
func ExtractArchive(archive, dest, name string) error {
	if strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz") {
		return extractTarGz(archive, dest)
	}
	return extractZip(archive, dest)
}

func resolveSourceDir(extractDir, subdir string, manifestNames []string) (string, error) {
	subdir = strings.TrimSpace(subdir)
	candidates := []string{extractDir}
	if subdir != "" {
		clean, err := cleanSubdir(subdir)
		if err != nil {
			return "", err
		}
		candidates = []string{filepath.Join(extractDir, clean)}
	}
	if singleRoot, ok := singleExtractedRoot(extractDir); ok {
		if subdir == "" {
			candidates = append(candidates, singleRoot)
		} else {
			clean, err := cleanSubdir(subdir)
			if err != nil {
				return "", err
			}
			candidates = append(candidates, filepath.Join(singleRoot, clean))
		}
	}
	for _, candidate := range candidates {
		if hasManifest(candidate, manifestNames) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("source missing %s under %q", strings.Join(manifestNames, "/"), subdir)
}

func cleanSubdir(subdir string) (string, error) {
	clean := filepath.Clean(subdir)
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("invalid source subdir %q", subdir)
	}
	return clean, nil
}

func singleExtractedRoot(extractDir string) (string, bool) {
	entries, err := os.ReadDir(extractDir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		return "", false
	}
	return filepath.Join(extractDir, entries[0].Name()), true
}

func hasManifest(dir string, manifestNames []string) bool {
	for _, name := range manifestNames {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// CopyEntryWithinBudget copies one archive entry, debiting *budget. It fails closed
// if the running decompressed total would exceed the cap, so an inflating archive
// can't fill the disk (zip/tar-bomb guard).
func CopyEntryWithinBudget(dst io.Writer, src io.Reader, budget *int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, *budget+1))
	*budget -= n
	if *budget < 0 {
		return fmt.Errorf("archive exceeds extract cap (possible zip bomb)")
	}
	return err
}

func extractTarGz(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gr.Close() }()
	tr := tar.NewReader(gr)
	budget := int64(MaxExtractBytes)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := safeArchiveTarget(dest, hdr.Name)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeSymlink, tar.TypeLink:
			// Links are not permitted in package archives: a link target is not
			// covered by safeArchiveTarget (which only validates the entry path),
			// so a link could point outside the extract dir. Reject explicitly.
			return fmt.Errorf("links not permitted in package archive: %s", hdr.Name)
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
			if err != nil {
				return err
			}
			if err := CopyEntryWithinBudget(out, tr, &budget); err != nil {
				_ = out.Close()
				return err
			}
			_ = out.Close()
		}
	}
}

func extractZip(archive, dest string) error {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	budget := int64(MaxExtractBytes)
	for _, f := range r.File {
		target, err := safeArchiveTarget(dest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode())
		if err != nil {
			_ = rc.Close()
			return err
		}
		if err := CopyEntryWithinBudget(out, rc, &budget); err != nil {
			_ = out.Close()
			_ = rc.Close()
			return err
		}
		_ = out.Close()
		_ = rc.Close()
	}
	return nil
}

func safeArchiveTarget(dest, name string) (string, error) {
	target := filepath.Join(dest, name)
	cleanDest := filepath.Clean(dest)
	cleanTarget := filepath.Clean(target)
	if cleanTarget != cleanDest && !strings.HasPrefix(cleanTarget, cleanDest+string(os.PathSeparator)) {
		return "", fmt.Errorf("invalid path in archive: %s", name)
	}
	return target, nil
}
