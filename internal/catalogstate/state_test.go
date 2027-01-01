package catalogstate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestReadSkillsCatalogReportsPluginCatalogFetchFailureSeparatelyFromFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	cfg := core.DefaultConfig()
	cfg.Plugins.CatalogURL = server.URL

	payload := ReadSkillsCatalog(context.Background(), nil, nil, &cfg)
	status := catalogSection(t, payload, "plugins")
	if status["state"] != catalogStatusUnavailable {
		t.Fatalf("plugin catalog state = %v, want %s", status["state"], catalogStatusUnavailable)
	}
	if status["fallback_used"] != true {
		t.Fatalf("plugin catalog fallback_used = %v, want true", status["fallback_used"])
	}
	if status["error"] == "" {
		t.Fatalf("plugin catalog status missing fetch error: %#v", status)
	}
	// The message reports the fetch only. The dashboard adds the fallback sentence from
	// fallback_used; when both said it, the notice read the same fact twice.
	if msg, _ := status["message"].(string); strings.Contains(strings.ToLower(msg), "fallback") {
		t.Fatalf("message %q repeats the fallback; fallback_used carries it", msg)
	}
	plugins, ok := payload["plugins"].([]map[string]any)
	if !ok || len(plugins) == 0 {
		t.Fatalf("plugins = %#v, want bundled fallback plugins", payload["plugins"])
	}
}

func TestReadSkillsCatalogReportsEmptyRegistrySkillsWithoutPluginFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()

	cfg := core.DefaultConfig()
	cfg.Plugins.CatalogURL = server.URL

	payload := ReadSkillsCatalog(context.Background(), nil, nil, &cfg)
	skillsStatus := catalogSection(t, payload, "skills")
	if skillsStatus["state"] != catalogStatusEmpty {
		t.Fatalf("skills catalog state = %v, want %s", skillsStatus["state"], catalogStatusEmpty)
	}
	if skillsStatus["count"] != 0 {
		t.Fatalf("skills catalog count = %v, want 0", skillsStatus["count"])
	}

	pluginStatus := catalogSection(t, payload, "plugins")
	if pluginStatus["state"] != catalogStatusEmpty {
		t.Fatalf("plugin catalog state = %v, want %s", pluginStatus["state"], catalogStatusEmpty)
	}
	if pluginStatus["fallback_used"] != true {
		t.Fatalf("plugin catalog fallback_used = %v, want true", pluginStatus["fallback_used"])
	}
	if pluginStatus["error"] != nil {
		t.Fatalf("empty plugin catalog should not be reported as fetch failure: %#v", pluginStatus)
	}
}

func TestReadSkillsCatalogReportsRemotePluginRowsWithoutInstallSources(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"name":"codex-cli","version":"1.0.0","description":"metadata only"}]`))
	}))
	defer server.Close()

	cfg := core.DefaultConfig()
	cfg.Plugins.CatalogURL = server.URL

	payload := ReadSkillsCatalog(context.Background(), nil, nil, &cfg)
	status := catalogSection(t, payload, "plugins")
	if status["state"] != catalogStatusAvailable {
		t.Fatalf("plugin catalog state = %v, want %s", status["state"], catalogStatusAvailable)
	}
	if status["installable_count"] != 0 {
		t.Fatalf("installable_count = %v, want 0", status["installable_count"])
	}
	if status["message"] != "Remote plugin catalog loaded, but its entries do not publish install sources." {
		t.Fatalf("message = %v", status["message"])
	}
}

func catalogSection(t *testing.T, payload map[string]any, name string) map[string]any {
	t.Helper()
	status, ok := payload["status"].(map[string]any)
	if !ok {
		t.Fatalf("catalog status type = %T", payload["status"])
	}
	section, ok := status[name].(map[string]any)
	if !ok {
		t.Fatalf("catalog status[%q] type = %T", name, status[name])
	}
	return section
}
