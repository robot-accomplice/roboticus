package skills

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/cmd/updatecmd"
	"roboticus/internal/core"
	"roboticus/internal/plugin"
	"roboticus/internal/pluginstate"

	"github.com/spf13/viper"
)

func TestPluginsCmds_DoNotUsePluginsAPILoopback(t *testing.T) {
	configurePluginsTestConfig(t, seedPluginManifest(t, "calculator"))

	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "server error"})
	}))
	defer cleanup()

	cmds := []struct {
		name string
		run  func() error
	}{
		{name: "list", run: func() error { return pluginsListCmd.RunE(pluginsListCmd, nil) }},
		{name: "info", run: func() error { return pluginsInfoCmd.RunE(pluginsInfoCmd, []string{"calculator"}) }},
		{name: "disable", run: func() error { return pluginsDisableCmd.RunE(pluginsDisableCmd, []string{"calculator"}) }},
		{name: "enable", run: func() error { return pluginsEnableCmd.RunE(pluginsEnableCmd, []string{"calculator"}) }},
	}
	for _, tt := range cmds {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
		})
	}
	if apiCalls != 0 {
		t.Fatalf("plugin read commands made %d API call(s), want 0", apiCalls)
	}
}

func TestPluginsEnableDisable_MutatesLocalPolicy(t *testing.T) {
	configPath := configurePluginsTestConfig(t, seedPluginManifest(t, "calculator"))

	if err := pluginsDisableCmd.RunE(pluginsDisableCmd, []string{"calculator"}); err != nil {
		t.Fatalf("plugins disable: %v", err)
	}
	assertPluginStatusFromConfig(t, configPath, "calculator", plugin.StatusDisabled)

	if err := pluginsEnableCmd.RunE(pluginsEnableCmd, []string{"calculator"}); err != nil {
		t.Fatalf("plugins enable: %v", err)
	}
	assertPluginStatusFromConfig(t, configPath, "calculator", plugin.StatusActive)
}

func TestPluginsReadCmds_LocalRegistry(t *testing.T) {
	configurePluginsTestDir(t, seedPluginManifest(t, "calculator"))

	data, err := readLocalPluginData()
	if err != nil {
		t.Fatalf("read local plugins: %v", err)
	}
	if data["evidence"] != "local_plugin_registry" {
		t.Fatalf("evidence = %v, want local_plugin_registry", data["evidence"])
	}
	plugins, err := readLocalPlugins()
	if err != nil {
		t.Fatalf("read local plugin list: %v", err)
	}
	if len(plugins) != 1 {
		t.Fatalf("plugins len = %d, want 1", len(plugins))
	}
	if plugins[0].Name != "calculator" || plugins[0].Version != "1.0.0" || len(plugins[0].Tools) != 1 {
		t.Fatalf("unexpected plugin info: %#v", plugins[0])
	}
}

func TestPluginsSearchCmd_RemoteCatalog(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROBOTICUS_CONFIG", configPath)

	manifest := updatecmd.RegistryManifest{
		Version: "v2026.04.10",
		Packs: updatecmd.RegistryPacks{
			Plugins: &updatecmd.PluginCatalog{
				Catalog: []updatecmd.PluginCatalogEntry{
					{Name: "claude-code", Version: "0.1.0", Description: "Delegate coding tasks", Author: "Roboticus", Tier: "official"},
					{Name: "weather", Version: "1.0.0", Description: "Forecast lookup", Author: "Community", Tier: "community"},
				},
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/registry/manifest.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(manifest)
	}))
	defer server.Close()

	origRegistry := updatecmd.UpdateRegistryURL
	origClient := updatecmd.UpdateHTTPClient
	updatecmd.UpdateRegistryURL = server.URL + "/registry/manifest.json"
	updatecmd.UpdateHTTPClient = server.Client()
	defer func() {
		updatecmd.UpdateRegistryURL = origRegistry
		updatecmd.UpdateHTTPClient = origClient
	}()

	if err := pluginsSearchCmd.RunE(pluginsSearchCmd, []string{"claude"}); err != nil {
		t.Fatalf("plugins search: %v", err)
	}
}

func TestPluginsSearchCmd_NoCatalog(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROBOTICUS_CONFIG", configPath)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(updatecmd.RegistryManifest{Version: "v2026.04.10"})
	}))
	defer server.Close()

	origRegistry := updatecmd.UpdateRegistryURL
	origClient := updatecmd.UpdateHTTPClient
	updatecmd.UpdateRegistryURL = server.URL
	updatecmd.UpdateHTTPClient = server.Client()
	defer func() {
		updatecmd.UpdateRegistryURL = origRegistry
		updatecmd.UpdateHTTPClient = origClient
	}()

	if err := pluginsSearchCmd.RunE(pluginsSearchCmd, []string{"claude"}); err == nil {
		t.Fatal("expected error when plugin catalog is unavailable")
	}
}

func configurePluginsTestDir(t *testing.T, dir string) {
	t.Helper()
	oldDir := viper.GetString("plugins.dir")
	oldPort := viper.GetInt("server.port")
	viper.Set("plugins.dir", dir)
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("plugins.dir", oldDir)
		viper.Set("server.port", oldPort)
	})
}

func configurePluginsTestConfig(t *testing.T, dir string) string {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	content := fmt.Sprintf("[plugins]\ndir = %q\n", dir)
	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	oldConfig := viper.GetString("config")
	oldDir := viper.GetString("plugins.dir")
	oldPort := viper.GetInt("server.port")
	viper.Set("config", configPath)
	viper.Set("plugins.dir", dir)
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("config", oldConfig)
		viper.Set("plugins.dir", oldDir)
		viper.Set("server.port", oldPort)
	})
	return configPath
}

func assertPluginStatusFromConfig(t *testing.T, configPath, name string, status plugin.PluginStatus) {
	t.Helper()
	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	data, err := pluginstate.ListInstalled(&cfg)
	if err != nil {
		t.Fatalf("list installed: %v", err)
	}
	plugins, ok := data["plugins"].([]plugin.PluginInfo)
	if !ok {
		t.Fatalf("plugins payload has unexpected type %T", data["plugins"])
	}
	for _, item := range plugins {
		if item.Name == name {
			if item.Status != status {
				t.Fatalf("plugin status = %s, want %s", item.Status, status)
			}
			return
		}
	}
	t.Fatalf("plugin %q not found in %#v", name, plugins)
}

func seedPluginManifest(t *testing.T, name string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `name = "` + name + `"
version = "1.0.0"
description = "Calculator plugin"

[[tools]]
name = "add"
description = "Add numbers"
`
	if err := os.WriteFile(filepath.Join(dir, "manifest.toml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}
