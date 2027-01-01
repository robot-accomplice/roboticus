// Code organization: test file split by responsibility (~500-line cap).
package updatecmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/testutil"
)

func isolateUpdateDaemonEndpoint(t *testing.T) {
	t.Helper()
	orig := updateDaemonEndpointFunc
	updateDaemonEndpointFunc = func(string) (string, string) { return "http://127.0.0.1:1", "" }
	t.Cleanup(func() { updateDaemonEndpointFunc = orig })
}

func TestRunUpdateAllOrchestratesBinaryProvidersAndSkills(t *testing.T) {
	isolateUpdateDaemonEndpoint(t)
	home := t.TempDir()
	testutil.SetHome(t, home)

	configPath := filepath.Join(home, "roboticus.toml")
	skillsDir := filepath.Join(home, "skills")
	testutil.WriteTOML(t, configPath, map[string]any{
		"skills": map[string]any{
			"directory": skillsDir,
		},
	}, 0o600)
	t.Setenv("ROBOTICUS_CONFIG", configPath)

	binaryBytes := []byte("fake binary")
	binaryHash := sha256.Sum256(binaryBytes)
	checksumBody := hex.EncodeToString(binaryHash[:]) + "  " + binaryName() + "\n"
	providersBody := "[providers.ollama]\nurl = \"http://localhost:11434\"\n"
	skillBody := "# Example skill\n"
	manifest := RegistryManifest{
		Version: "v2026.04.10",
		Packs: RegistryPacks{
			Providers: ProviderPack{
				Path:   "providers.toml",
				SHA256: BytesSHA256([]byte(providersBody)),
			},
			Skills: SkillPack{
				Path: "skills/",
				Files: map[string]string{
					"example.md": BytesSHA256([]byte(skillBody)),
				},
			},
		},
	}

	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(LatestRelease{
				TagName: "v2026.04.10",
				Assets: []ReleaseAsset{
					{Name: binaryName(), BrowserDownloadURL: serverURL + "/downloads/" + binaryName()},
					{Name: "SHA256SUMS.txt", BrowserDownloadURL: serverURL + "/downloads/SHA256SUMS.txt"},
				},
			})
		case "/downloads/" + binaryName():
			_, _ = w.Write(binaryBytes)
		case "/downloads/SHA256SUMS.txt":
			_, _ = w.Write([]byte(checksumBody))
		case "/registry/manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(manifest)
		case "/registry/providers.toml":
			_, _ = w.Write([]byte(providersBody))
		case "/registry/skills/example.md":
			_, _ = w.Write([]byte(skillBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	serverURL = server.URL

	origCheckURL := updateCheckURL
	origClient := UpdateHTTPClient
	origRegistryURL := UpdateRegistryURL
	origBinaryFunc := updateBinaryFunc
	origMaintenance := updateMaintenance
	updateCheckURL = server.URL + "/releases/latest"
	UpdateHTTPClient = server.Client()
	UpdateRegistryURL = server.URL + "/registry/manifest.json"
	calledBinary := false
	calledMaintenance := false
	updateBinaryFunc = func(ctx context.Context, rel LatestRelease, skipConfirm bool) error {
		calledBinary = true
		if rel.TagName != "v2026.04.10" {
			t.Fatalf("unexpected release tag: %s", rel.TagName)
		}
		return nil
	}
	updateMaintenance = func(path string) error {
		calledMaintenance = true
		if path != configPath {
			t.Fatalf("maintenance path = %q, want %q", path, configPath)
		}
		return nil
	}
	defer func() {
		updateCheckURL = origCheckURL
		UpdateHTTPClient = origClient
		UpdateRegistryURL = origRegistryURL
		updateBinaryFunc = origBinaryFunc
		updateMaintenance = origMaintenance
	}()

	if err := runUpdateAllWithOptions(context.Background(), updateAllOptions{CurrentVersion: "2026.04.05", Yes: true}); err != nil {
		t.Fatalf("runUpdateAll: %v", err)
	}
	if !calledBinary {
		t.Fatal("expected binary update to run")
	}
	if !calledMaintenance {
		t.Fatal("expected maintenance to run")
	}

	state, err := loadUpdateState()
	if err != nil {
		t.Fatalf("loadUpdateState: %v", err)
	}
	if state.BinaryVersion != "2026.04.10" {
		t.Fatalf("binary version = %q", state.BinaryVersion)
	}
	if state.InstalledContent.Providers == nil || state.InstalledContent.Skills == nil {
		t.Fatalf("expected provider and skills state, got %#v", state)
	}
	if _, err := os.Stat(filepath.Join(skillsDir, "example.md")); err != nil {
		t.Fatalf("expected skill file to be installed: %v", err)
	}
}

func TestApplyRemovedLegacyConfigMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	before := "[security]\nallowed_models = [\"gpt-4\"]\nworkspace_only = true\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := applyRemovedLegacyConfigMigration(path); err != nil {
		t.Fatalf("applyRemovedLegacyConfigMigration: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(after), "allowed_models") {
		t.Fatalf("expected allowed_models to be removed, got %s", after)
	}
}

func TestRunUpdateAll_DefaultModeDoesNotFailOnProviderPackMismatch(t *testing.T) {
	isolateUpdateDaemonEndpoint(t)
	home := t.TempDir()
	testutil.SetHome(t, home)

	configPath := filepath.Join(home, "roboticus.toml")
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}

	declaredHash := BytesSHA256([]byte("manifest says this"))
	servedProviders := "registry serves something else"
	servedSkill := "# example\n"
	manifest := RegistryManifest{
		Version: "v2026.04.10",
		Packs: RegistryPacks{
			Providers: ProviderPack{
				Path:   "packs/providers.toml",
				SHA256: declaredHash,
			},
			Skills: SkillPack{
				Path: "packs/skills/",
				Files: map[string]string{
					"example.md": BytesSHA256([]byte(servedSkill)),
				},
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/registry/manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(manifest)
		case "/registry/packs/providers.toml":
			_, _ = w.Write([]byte(servedProviders))
		case "/registry/packs/skills/example.md":
			_, _ = w.Write([]byte(servedSkill))
		case "/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(LatestRelease{
				TagName: "v2026.04.10",
				HTMLURL: "https://example.com/releases/v2026.04.10",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	origCheckURL := updateCheckURL
	origClient := UpdateHTTPClient
	origRegistryURL := UpdateRegistryURL
	origBinaryFunc := updateBinaryFunc
	origMaintenance := updateMaintenance
	updateCheckURL = server.URL + "/releases/latest"
	UpdateHTTPClient = server.Client()
	UpdateRegistryURL = server.URL + "/registry/manifest.json"
	updateBinaryFunc = func(ctx context.Context, rel LatestRelease, skipConfirm bool) error { return nil }
	updateMaintenance = func(path string) error { return nil }
	defer func() {
		updateCheckURL = origCheckURL
		UpdateHTTPClient = origClient
		UpdateRegistryURL = origRegistryURL
		updateBinaryFunc = origBinaryFunc
		updateMaintenance = origMaintenance
	}()

	if err := runUpdateAllWithOptions(context.Background(), updateAllOptions{CurrentVersion: "2026.04.05", Yes: true}); err != nil {
		t.Fatalf("runUpdateAll should preserve binary success when provider refresh is stale: %v", err)
	}

	state, err := loadUpdateState()
	if err != nil {
		t.Fatalf("loadUpdateState: %v", err)
	}
	if state.BinaryVersion != "2026.04.10" {
		t.Fatalf("binary version = %q, want 2026.04.10", state.BinaryVersion)
	}
	if state.InstalledContent.Providers != nil {
		t.Fatalf("providers state should remain unset after skipped refresh: %#v", state.InstalledContent.Providers)
	}
	if state.InstalledContent.Skills == nil {
		t.Fatalf("skills state should still be updated on successful skills refresh")
	}
}

func TestRunUpdateAll_RefreshConfigStillFailsOnProviderPackMismatch(t *testing.T) {
	isolateUpdateDaemonEndpoint(t)
	home := t.TempDir()
	testutil.SetHome(t, home)

	configPath := filepath.Join(home, "roboticus.toml")
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}

	declaredHash := BytesSHA256([]byte("manifest says this"))
	servedProviders := "registry serves something else"
	manifest := RegistryManifest{
		Version: "v2026.04.10",
		Packs: RegistryPacks{
			Providers: ProviderPack{
				Path:   "packs/providers.toml",
				SHA256: declaredHash,
			},
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/registry/manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(manifest)
		case "/registry/packs/providers.toml":
			_, _ = w.Write([]byte(servedProviders))
		case "/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(LatestRelease{
				TagName: "v2026.04.10",
				HTMLURL: "https://example.com/releases/v2026.04.10",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	origCheckURL := updateCheckURL
	origClient := UpdateHTTPClient
	origRegistryURL := UpdateRegistryURL
	origBinaryFunc := updateBinaryFunc
	origMaintenance := updateMaintenance
	updateCheckURL = server.URL + "/releases/latest"
	UpdateHTTPClient = server.Client()
	UpdateRegistryURL = server.URL + "/registry/manifest.json"
	updateBinaryFunc = func(ctx context.Context, rel LatestRelease, skipConfirm bool) error { return nil }
	updateMaintenance = func(path string) error { return nil }
	defer func() {
		updateCheckURL = origCheckURL
		UpdateHTTPClient = origClient
		UpdateRegistryURL = origRegistryURL
		updateBinaryFunc = origBinaryFunc
		updateMaintenance = origMaintenance
	}()

	err := runUpdateAllWithOptions(context.Background(), updateAllOptions{CurrentVersion: "2026.04.05", Yes: true, RefreshConfig: true})
	if err == nil {
		t.Fatal("expected refresh-config mode to fail on provider pack checksum mismatch")
	}
	if !strings.Contains(err.Error(), "provider update failed") || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("unexpected error: %v", err)
	}
}
