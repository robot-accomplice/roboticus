package pluginstate

import (
	"archive/zip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

func TestBuildRegistryScansConfiguredPluginDir(t *testing.T) {
	dir := writePluginManifest(t, "calculator")
	cfg := core.DefaultConfig()
	cfg.Plugins.Dir = filepath.Dir(dir)

	reg, err := BuildRegistry(&cfg, true)
	if err != nil {
		t.Fatalf("BuildRegistry: %v", err)
	}
	plugins := reg.List()
	if len(plugins) != 1 {
		t.Fatalf("plugins len = %d, want 1", len(plugins))
	}
	if plugins[0].Name != "calculator" || plugins[0].Status != "active" {
		t.Fatalf("unexpected plugin: %#v", plugins[0])
	}
}

func TestListInstalledEvidence(t *testing.T) {
	dir := writePluginManifest(t, "calculator")
	cfg := core.DefaultConfig()
	cfg.Plugins.Dir = filepath.Dir(dir)

	data, err := ListInstalled(&cfg)
	if err != nil {
		t.Fatalf("ListInstalled: %v", err)
	}
	if data["evidence"] != "local_plugin_registry" {
		t.Fatalf("evidence = %v", data["evidence"])
	}
	if data["source"] != cfg.Plugins.Dir {
		t.Fatalf("source = %v, want %s", data["source"], cfg.Plugins.Dir)
	}
}

func TestResolveCatalogEntryRejectsMetadataOnlyFallbacks(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Plugins.CatalogURL = ""

	_, err := ResolveCatalogEntry(t.Context(), &cfg, "codex-cli")
	if !errors.Is(err, ErrInvalidInstallRequest) {
		t.Fatalf("ResolveCatalogEntry error = %v, want ErrInvalidInstallRequest", err)
	}
}

func TestFetchPluginSourceResolvesGitHubStyleArchiveRoot(t *testing.T) {
	archivePath := writePluginZip(t, "roboticus-plugins-main/plugins/codex-cli/manifest.toml")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, archivePath)
	}))
	defer server.Close()

	sourceDir, cleanup, err := fetchPluginSource(t.Context(), server.URL+"/source.zip", "plugins/codex-cli")
	if err != nil {
		t.Fatalf("fetchPluginSource: %v", err)
	}
	defer cleanup()

	if !hasPluginManifest(sourceDir) {
		t.Fatalf("resolved source dir %q does not contain a plugin manifest", sourceDir)
	}
}

func writePluginManifest(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `name = "` + name + `"
version = "1.0.0"

[[tools]]
name = "add"
description = "Add numbers"
`
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writePluginZip(t *testing.T, manifestPath string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zipWriter := zip.NewWriter(file)
	writer, err := zipWriter.Create(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("name = \"codex-cli\"\nversion = \"1.0.0\"\n")); err != nil {
		t.Fatal(err)
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// The install name becomes a directory under the plugins root, and a failed load removes it. A
// name that is not one plain segment must be refused before any file is written, or "../x"
// writes outside the root and a failed load then deletes the target directory.
func TestInstallPluginRefusesNamesThatLeaveThePluginsRoot(t *testing.T) {
	root := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Plugins.Dir = filepath.Join(root, "plugins")
	if err := os.MkdirAll(cfg.Plugins.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(root, "victim")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../escaped", "../victim", "a/b", "..", "/abs", `a\b`} {
		_, err := InstallPlugin(context.Background(), &cfg, nil, nil, nil, InstallRequest{Name: name, Content: "echo hi"})
		if !errors.Is(err, ErrInvalidInstallRequest) {
			t.Errorf("InstallPlugin(%q) err = %v, want ErrInvalidInstallRequest", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "escaped")); !os.IsNotExist(err) {
		t.Errorf("a directory was written outside the plugins root: stat err = %v", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Errorf("a directory outside the plugins root was touched: %v", err)
	}
}
