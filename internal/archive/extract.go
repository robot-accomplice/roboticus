package archive

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// FileModeFunc returns the final mode an extracted regular file should have,
// keyed by its archive entry name. Extractor chmods each written file to this
// exact mode (not subject to umask) so executable bits survive a restrictive
// umask on the install host.
type FileModeFunc func(name string) fs.FileMode

// Extractor unpacks a release archive into a destination root, applying a
// caller-supplied per-file mode policy. It is the testable core of the
// self-update extract layer; callers inject the archive label (for error
// messages) and the mode policy (constant for data packs, executable-aware for
// the voice runtime).
type Extractor struct {
	// Kind labels the archive in unsupported-entry errors, e.g. "voice runtime".
	Kind string
	// Mode decides each regular file's final mode by entry name.
	Mode FileModeFunc
}

// SafeArchiveTarget resolves a tar/zip entry name to an absolute path inside
// destRoot. It returns skip==true for the harmless archive ROOT entry ("." or
// "./") — which maps to destRoot and carries nothing to extract — and an error
// for any entry that escapes destRoot (absolute, "..", or prefix-escape). Every
// extract loop shares this one rule.
func SafeArchiveTarget(destRoot, name string) (target string, skip bool, err error) {
	if strings.Contains(name, "..") {
		return "", false, fmt.Errorf("unsafe archive path %q", name)
	}
	cleanName := filepath.Clean(name)
	if cleanName == "." {
		return "", true, nil
	}
	if filepath.IsAbs(cleanName) || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) || cleanName == ".." {
		return "", false, fmt.Errorf("unsafe archive path %q", name)
	}
	absRoot, err := filepath.Abs(destRoot)
	if err != nil {
		return "", false, err
	}
	absTarget, err := filepath.Abs(filepath.Join(absRoot, cleanName))
	if err != nil {
		return "", false, err
	}
	if !strings.HasPrefix(absTarget, absRoot+string(filepath.Separator)) {
		return "", false, fmt.Errorf("unsafe archive path %q", name)
	}
	return absTarget, false, nil
}

// TarGz extracts a gzip-compressed tar archive into destRoot.
func (e Extractor) TarGz(archivePath, destRoot string) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		target, skip, err := SafeArchiveTarget(destRoot, header.Name)
		if err != nil {
			return err
		}
		if skip {
			continue
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := e.writeReg(destRoot, target, tr, header.Name); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := e.writeSymlink(destRoot, target, header.Linkname); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported %s archive entry %q", e.Kind, header.Name)
		}
	}
}

// Zip extracts a zip archive into destRoot.
func (e Extractor) Zip(archivePath, destRoot string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer func() { _ = reader.Close() }()
	for _, entry := range reader.File {
		target, skip, err := SafeArchiveTarget(destRoot, entry.Name)
		if err != nil {
			return err
		}
		if skip {
			continue
		}
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		in, err := entry.Open()
		if err != nil {
			return err
		}
		err = e.writeReg(destRoot, target, in, entry.Name)
		_ = in.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// writeSymlink creates the symlink at target pointing at linkname, preserving the
// archive's relative link (release runtime archives ship versioned-dylib chains,
// e.g. libggml-cpu.0.dylib -> libggml-cpu.0.15.1.dylib). Two containment checks
// apply: the link's resolved destination must stay within destRoot (an absolute
// or ".."-escaping target is rejected), AND the link is not created through a
// symlinked parent component (ensureContainedParent). So a malicious archive can
// neither plant a link pointing outside the tree nor write one through a symlink
// it planted earlier. Re-extraction is idempotent — any existing entry at target
// is removed first.
func (e Extractor) writeSymlink(destRoot, target, linkname string) error {
	// Reject rooted or parent-traversing targets under either OS convention.
	// filepath.IsAbs misses a leading-"/" path on Windows (it is drive-relative
	// there, not absolute) and a "\"-rooted path on Unix, so check both separators
	// explicitly. Legitimate runtime-archive links are always relative dylib-chain
	// names (e.g. libggml-cpu.0.15.1.dylib), so a rooted or ".."-containing target
	// is never valid.
	if filepath.IsAbs(linkname) || strings.HasPrefix(linkname, "/") || strings.HasPrefix(linkname, `\`) || strings.Contains(linkname, "..") {
		return fmt.Errorf("unsafe %s symlink target %q", e.Kind, linkname)
	}
	absRoot, err := filepath.Abs(destRoot)
	if err != nil {
		return err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(absTarget, absRoot+string(filepath.Separator)) {
		return fmt.Errorf("unsafe %s symlink path %q", e.Kind, target)
	}
	absResolved, err := filepath.Abs(filepath.Join(filepath.Dir(absTarget), linkname))
	if err != nil {
		return err
	}
	if !strings.HasPrefix(absResolved, absRoot+string(filepath.Separator)) {
		return fmt.Errorf("unsafe %s symlink target %q", e.Kind, linkname)
	}
	relLink, err := filepath.Rel(filepath.Dir(absTarget), absResolved)
	if err != nil || filepath.IsAbs(relLink) || strings.HasPrefix(relLink, "..") {
		return fmt.Errorf("unsafe %s symlink target %q", e.Kind, linkname)
	}
	if err := e.ensureContainedParent(absRoot, absTarget); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(absTarget), 0o755); err != nil {
		return err
	}
	if err := os.Remove(absTarget); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Symlink(relLink, absTarget)
}

// ensureContainedParent verifies that no existing path component between destRoot
// and target's parent is a symlink. Lexical validation (SafeArchiveTarget) keeps
// the entry NAME inside destRoot, but the kernel follows symlinks at write time:
// without this, an archive could plant an in-tree symlinked directory and a later
// entry written through it would escape destRoot. Any already-present symlinked
// component (from an earlier entry, a prior extraction, or a concurrent writer) is
// rejected; components that do not yet exist are fine — MkdirAll creates them as
// real directories.
func (e Extractor) ensureContainedParent(destRoot, target string) error {
	root, err := filepath.Abs(destRoot)
	if err != nil {
		return err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	dir := filepath.Dir(absTarget)
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("unsafe %s archive path: parent %q is a symlink", e.Kind, cur)
		}
	}
	return nil
}

// writeReg writes one regular file at target from r, then chmods it to the
// caller's exact mode policy so executable bits survive a restrictive umask. It
// refuses to write through a symlinked parent (ensureContainedParent) or a
// symlinked leaf (removed first), so a planted symlink can never redirect the
// write outside destRoot.
func (e Extractor) writeReg(destRoot, target string, r io.Reader, name string) error {
	if err := e.ensureContainedParent(destRoot, target); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if fi, err := os.Lstat(target); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(target); err != nil {
			return err
		}
	}
	mode := e.Mode(name)
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, r)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Chmod(target, mode)
}
