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
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/netguard"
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
	parsedURL, err := validateSourceURL(ctx, sourceURL)
	if err != nil {
		return "", func() {}, err
	}

	tmpDir, err := os.MkdirTemp("", "roboticus-pkg-source-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(tmpDir) }

	archivePath := filepath.Join(tmpDir, "source")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		cleanup()
		return "", func() {}, err
	}
	client := newPackageHTTPClient(60 * time.Second)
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
	if err := ExtractArchive(archivePath, extractDir, parsedURL.Path); err != nil {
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

// validateSourceURL validates that rawURL is a well-formed http(s) URL with a
// non-empty host, no embedded credentials, and a host permitted by netguard
// (blocking private, link-local, multicast, and cloud-metadata addresses while
// allowing explicit loopback literals used by local development and tests).
func validateSourceURL(ctx context.Context, rawURL string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid source URL: %w", err)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return nil, fmt.Errorf("unsupported source URL scheme %q", parsed.Scheme)
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("source URL must not contain credentials")
	}
	host := parsed.Hostname()
	if host == "" {
		return nil, fmt.Errorf("source URL has no host")
	}
	if !netguard.IsLoopbackHost(host) {
		if _, err := netguard.PublicIPForHost(ctx, netguard.DefaultResolver, host); err != nil {
			return nil, fmt.Errorf("source URL host blocked: %w", err)
		}
	}
	return parsed, nil
}

// newPackageHTTPClient builds an HTTP client that re-validates every dial
// destination and redirect hop against netguard (blocking private/metadata
// addresses and DNS rebinding, while permitting explicit loopback literals).
func newPackageHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if netguard.IsLoopbackHost(host) {
				return dialer.DialContext(ctx, network, address)
			}
			ip, err := netguard.PublicIPForHost(ctx, netguard.DefaultResolver, host)
			if err != nil {
				return nil, fmt.Errorf("egress blocked: %w", err)
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if _, err := validateSourceURL(req.Context(), req.URL.String()); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}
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
	absExtract, err := filepath.Abs(extractDir)
	if err != nil {
		return "", err
	}
	subdir = strings.TrimSpace(subdir)
	candidates := []string{absExtract}
	if subdir != "" {
		clean, err := cleanSubdir(subdir)
		if err != nil {
			return "", err
		}
		absCand, err := filepath.Abs(filepath.Join(absExtract, clean))
		if err != nil || !strings.HasPrefix(absCand, absExtract+string(filepath.Separator)) {
			return "", fmt.Errorf("invalid source subdir %q", subdir)
		}
		candidates = []string{absCand}
	}
	if singleRoot, ok := singleExtractedRoot(absExtract); ok {
		if subdir == "" {
			candidates = append(candidates, singleRoot)
		} else {
			clean, err := cleanSubdir(subdir)
			if err != nil {
				return "", err
			}
			absCand, err := filepath.Abs(filepath.Join(singleRoot, clean))
			if err != nil || !strings.HasPrefix(absCand, absExtract+string(filepath.Separator)) {
				return "", fmt.Errorf("invalid source subdir %q", subdir)
			}
			candidates = append(candidates, absCand)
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
	if strings.Contains(subdir, "..") {
		return "", fmt.Errorf("invalid source subdir %q", subdir)
	}
	clean := filepath.Clean(subdir)
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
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
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	for _, name := range manifestNames {
		if strings.Contains(name, "..") {
			continue
		}
		candidate, err := filepath.Abs(filepath.Join(absDir, name))
		if err != nil || !strings.HasPrefix(candidate, absDir+string(filepath.Separator)) {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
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
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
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
		target, skip, err := safeArchiveTarget(dest, hdr.Name)
		if err != nil {
			return err
		}
		if skip {
			continue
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
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	r, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	budget := int64(MaxExtractBytes)
	for _, f := range r.File {
		target, skip, err := safeArchiveTarget(dest, f.Name)
		if err != nil {
			return err
		}
		if skip {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("links not permitted in package archive: %s", f.Name)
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

func safeArchiveTarget(dest, name string) (string, bool, error) {
	if strings.Contains(name, "..") {
		return "", false, fmt.Errorf("invalid path in archive: %s", name)
	}
	cleanName := filepath.Clean(name)
	if cleanName == "." {
		return "", true, nil
	}
	if filepath.IsAbs(cleanName) || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) || cleanName == ".." {
		return "", false, fmt.Errorf("invalid path in archive: %s", name)
	}
	absDest, err := filepath.Abs(dest)
	if err != nil {
		return "", false, err
	}
	absTarget, err := filepath.Abs(filepath.Join(absDest, cleanName))
	if err != nil {
		return "", false, err
	}
	if !strings.HasPrefix(absTarget, absDest+string(filepath.Separator)) {
		return "", false, fmt.Errorf("invalid path in archive: %s", name)
	}
	return absTarget, false, nil
}
