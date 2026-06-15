// Code organization: part of package pluginstate, split from registry.go (~500-line cap).
package pluginstate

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

func fetchPluginSource(ctx context.Context, sourceURL, sourceSubdir string) (string, func(), error) {
	tmpDir, err := os.MkdirTemp("", "roboticus-plugin-source-*")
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
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		cleanup()
		return "", func() {}, fmt.Errorf("download plugin source: status %d", resp.StatusCode)
	}
	out, err := os.Create(archivePath)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	// Cap the download so a malicious or runaway source can't exhaust disk.
	n, err := io.Copy(out, io.LimitReader(resp.Body, maxPluginDownloadBytes+1))
	if err != nil {
		_ = out.Close()
		cleanup()
		return "", func() {}, err
	}
	if n > maxPluginDownloadBytes {
		_ = out.Close()
		cleanup()
		return "", func() {}, fmt.Errorf("plugin source exceeds %d-byte download cap", maxPluginDownloadBytes)
	}
	if err := out.Close(); err != nil {
		cleanup()
		return "", func() {}, err
	}
	extractDir := filepath.Join(tmpDir, "extract")
	switch {
	case strings.HasSuffix(sourceURL, ".tar.gz"):
		err = extractTarGz(archivePath, extractDir)
	default:
		err = extractZip(archivePath, extractDir)
	}
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	sourceDir, err := resolvePluginSourceDir(extractDir, sourceSubdir)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	return sourceDir, cleanup, nil
}

func resolvePluginSourceDir(extractDir, sourceSubdir string) (string, error) {
	subdir := strings.TrimSpace(sourceSubdir)
	candidates := []string{extractDir}
	if subdir != "" {
		cleanSubdir, err := cleanArchiveSubdir(subdir)
		if err != nil {
			return "", err
		}
		candidates = []string{filepath.Join(extractDir, cleanSubdir)}
	}
	if singleRoot, ok := singleExtractedRoot(extractDir); ok {
		if subdir == "" {
			candidates = append(candidates, singleRoot)
		} else {
			cleanSubdir, err := cleanArchiveSubdir(subdir)
			if err != nil {
				return "", err
			}
			candidates = append(candidates, filepath.Join(singleRoot, cleanSubdir))
		}
	}
	for _, candidate := range candidates {
		if hasPluginManifest(candidate) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("plugin source missing manifest.toml or manifest.yaml under %q", sourceSubdir)
}

func cleanArchiveSubdir(subdir string) (string, error) {
	clean := filepath.Clean(subdir)
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("invalid plugin source_subdir %q", subdir)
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

func hasPluginManifest(dir string) bool {
	for _, name := range pluginManifestFiles {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

const (
	// maxPluginDownloadBytes caps the compressed plugin source download.
	maxPluginDownloadBytes = 100 << 20 // 100 MiB
	// maxPluginExtractBytes caps total DECOMPRESSED output across all entries —
	// the zip/tar-bomb guard (a tiny archive can inflate to gigabytes).
	maxPluginExtractBytes = 500 << 20 // 500 MiB
)

// copyEntryWithinBudget copies one archive entry, debiting *budget. It fails
// closed if the running decompressed total would exceed the cap, so an inflating
// archive can't fill the disk.
func copyEntryWithinBudget(dst io.Writer, src io.Reader, budget *int64) error {
	n, err := io.Copy(dst, io.LimitReader(src, *budget+1))
	*budget -= n
	if *budget < 0 {
		return fmt.Errorf("plugin archive exceeds %d-byte extract cap (possible zip bomb)", int64(maxPluginExtractBytes))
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
	budget := int64(maxPluginExtractBytes)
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
			if err := copyEntryWithinBudget(out, tr, &budget); err != nil {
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
	budget := int64(maxPluginExtractBytes)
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
		if err := copyEntryWithinBudget(out, rc, &budget); err != nil {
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
