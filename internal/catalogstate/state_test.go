package catalogstate

import (
	"context"
	"net/http"
	"net/http/httptest"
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
