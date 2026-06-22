package appstate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// tarGzAppFixture builds the fixture app on disk and returns a .tar.gz of it nested
// under <rootPrefix>/test-app/ — mirroring GitHub's single-root archive wrapper.
func tarGzAppFixture(t *testing.T, rootPrefix string) []byte {
	t.Helper()
	src := t.TempDir()
	writeFixtureApp(t, src)

	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	err := filepath.Walk(src, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		name := filepath.ToSlash(filepath.Join(rootPrefix, "test-app", rel))
		if info.IsDir() {
			return tw.WriteHeader(&tar.Header{Name: name + "/", Mode: 0o755, Typeflag: tar.TypeDir})
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestInstallByName_RemoteArchive proves the remote path: fetch a .tar.gz over HTTP,
// resolve the app subdir within the single-root wrapper, and materialize the profile.
func TestInstallByName_RemoteArchive(t *testing.T) {
	archive := tarGzAppFixture(t, "roboticus-apps-main")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer srv.Close()

	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	res, err := InstallByName(context.Background(), InstallByNameOptions{
		Name:         "test-app",
		Source:       srv.URL + "/roboticus-apps.tar.gz",
		ProfilesRoot: profilesRoot,
	})
	if err != nil {
		t.Fatalf("remote install: %v", err)
	}
	if res.Name != "test-app" || res.SkillsCount != 2 || res.SubagentsCount != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(res.ProfileDir, "roboticus.toml")); err != nil {
		t.Errorf("profile config missing after remote install: %v", err)
	}
}

// TestInstallByName_LocalCollection proves resolving a name against a local
// roboticus-apps checkout directory.
func TestInstallByName_LocalCollection(t *testing.T) {
	coll := t.TempDir()
	writeFixtureApp(t, filepath.Join(coll, "test-app"))
	profilesRoot := filepath.Join(t.TempDir(), "profiles")
	res, err := InstallByName(context.Background(), InstallByNameOptions{
		Name:         "test-app",
		Source:       coll,
		ProfilesRoot: profilesRoot,
	})
	if err != nil {
		t.Fatalf("local install: %v", err)
	}
	if res.Name != "test-app" {
		t.Fatalf("unexpected result: %+v", res)
	}
}
