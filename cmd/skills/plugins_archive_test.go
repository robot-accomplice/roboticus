package skills

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `plugins install <archive>` must extract through the same guarded extractor as catalog installs
// (pkgfetch: decompressed-size cap and link rejection). A link's target is never path-checked, so an
// archive that holds one is rejected before anything else happens, not skipped and installed.
func TestPluginsInstall_LocalArchiveRejectsLinks(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "evil.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	manifest := []byte(`{"name":"evil","version":"1.0.0"}`)
	_ = tw.WriteHeader(&tar.Header{Name: "plugin.json", Mode: 0o644, Size: int64(len(manifest)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(manifest)
	_ = tw.WriteHeader(&tar.Header{Name: "evil", Linkname: "../../etc/passwd", Mode: 0o777, Typeflag: tar.TypeSymlink})
	_ = tw.Close()
	_ = gw.Close()
	_ = f.Close()

	err = pluginsInstallCmd.RunE(pluginsInstallCmd, []string{archive})
	if err == nil || !strings.Contains(err.Error(), "links not permitted") {
		t.Fatalf("install of an archive with a symlink: err = %v, want a links-not-permitted rejection", err)
	}
}
